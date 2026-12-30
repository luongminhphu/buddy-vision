import AVFoundation
import CoreImage
import PhotosUI
import SwiftUI
import Vision
import VisionKit

/// Adds cameras by the QR code on their labels. Pictures stay on the phone; only the text of the code goes to the server, which knows what it means.
struct LabelSections: View {
    let api: API
    @State private var state = Opening.asking
    @State private var tags: [Tag] = []
    @State private var seen: Set<String> = []
    @State private var told: String? // about a code or a photo that led to no camera
    @State private var lit = false
    @State private var photo: PhotosPickerItem?

    private enum Opening { case asking, open, denied, unable }

    /// What came of a label, or what it still takes.
    nonisolated struct Answer: Codable {
        var state, message, name, url: String // state is added, here, new, password, choose, closed, away or unknown
        var ask: Bool // it takes a password from the person
        var choices: [Choice]

        struct Choice: Codable { var url, name, host: String }
    }

    /// One label, from its first reading until the camera is here.
    @Observable final class Tag: Identifiable {
        let text: String
        var answer: Answer?
        var failed: String?
        var busy = false
        var password = ""

        init(_ text: String) { self.text = text }
    }

    private nonisolated struct Ask: Encodable { var text, url, password: String; var new: Bool }

    var body: some View {
        Section {
            if state == .open {
                LabelScanner { take($0) }
                    .frame(height: 300).listRowInsets(EdgeInsets())
                    .overlay { RoundedRectangle(cornerRadius: 18).stroke(.white, lineWidth: 3).frame(width: 220, height: 220).allowsHitTesting(false) }
                    .accessibilityLabel("Đưa mã QR trên tem vào khung. Quét xong một camera thì quét tiếp camera khác.")
                if AVCaptureDevice.default(for: .video)?.hasTorch == true { Button(lit ? "Tắt đèn" : "Bật đèn", systemImage: lit ? "flashlight.on.fill" : "flashlight.off.fill") { light(!lit) } }
            }
            if state == .denied { Link("Mở Cài đặt", destination: URL(string: UIApplication.openSettingsURLString)!) }
            PhotosPicker(selection: $photo, matching: .images) { Label("Dùng ảnh tem", systemImage: "photo") }
        } header: {
            TipHeader("Quét tem camera", "label")
        } footer: {
            if let told { Text(told) } else {
                switch state {
                case .asking: Text("Đang mở camera của thiết bị này.")
                case .open: Text("Đưa mã QR trên tem vào khung. Quét xong một camera thì quét tiếp camera khác.")
                case .denied: Text("Không mở được camera. Hãy cho phép trong Cài đặt của iPhone, hoặc chụp ảnh tem rồi bấm Dùng ảnh tem.")
                case .unable: Text("Thiết bị này không quét trực tiếp được. Hãy chụp ảnh tem rồi bấm Dùng ảnh tem.")
                }
            }
        }
        .sensoryFeedback(.impact, trigger: seen.count)
        .task {
            for picture in api.demo?.labelPhotos ?? [] { await read(picture) }
            guard DataScannerViewController.isSupported else { return state = .unable }
            state = await AVCaptureDevice.requestAccess(for: .video) && DataScannerViewController.isAvailable ? .open : .denied
        }
        .onDisappear { lit = false } // the lamp goes out with the camera
        .onChange(of: photo) { _, picked in
            guard let picked else { return }
            photo = nil
            Task {
                guard let data = try? await picked.loadTransferable(type: Data.self) else { return tell(tr("Không mở được ảnh này. Hãy chọn ảnh khác.")) }
                await read(data)
            }
        }
        ForEach(tags) { tag in Section { row(tag) } }
    }

    @ViewBuilder
    private func row(_ tag: Tag) -> some View {
        @Bindable var tag = tag
        let state = tag.failed == nil ? tag.answer?.state ?? "" : "failed", ok = ["added", "here"].contains(state)
        if tag.busy, tag.answer == nil { HStack(spacing: 12) { ProgressView(); Text("Đã đọc tem. Đang tìm camera trong mạng.") } } else {
            Label {
                VStack(alignment: .leading) {
                    if let name = tag.answer?.name, !name.isEmpty { Text(name).font(.headline) }
                    Text(tag.failed ?? tag.answer?.message ?? "").font(.subheadline)
                }
            } icon: { Image(systemName: ok ? "checkmark.circle.fill" : tag.failed == nil ? "web.camera" : "exclamationmark.triangle.fill") }
            Group {
                switch state {
                case "added", "here": EmptyView()
                case "failed", "away", "closed":
                    Button("Thử lại", systemImage: "arrow.clockwise") { tag.answer = nil; send(tag) }
                case "choose":
                    ForEach(tag.answer?.choices ?? [], id: \.url) { choice in
                        Button { send(tag, url: choice.url) } label: { LabeledContent(choice.name.isEmpty ? choice.host : choice.name, value: choice.host) }
                    }
                default:
                    let new = state == "new", ask = tag.answer?.ask == true
                    if ask {
                        // A first password is never shown again, so it is typed in the open.
                        if new { TextField("Mật khẩu mới", text: $tag.password).textInputAutocapitalization(.never).autocorrectionDisabled() } else { SecureField("Mật khẩu", text: $tag.password) }
                    }
                    Button(new ? "Đặt mật khẩu và thêm" : "Thêm camera") { send(tag, url: tag.answer?.url ?? "", password: ask ? tag.password : "", new: new) }
                        .disabled(ask && tag.password.isEmpty)
                }
            }
            .disabled(tag.busy)
            if tag.busy { ProgressView().frame(maxWidth: .infinity) }
        }
    }

    /// Searches a photo of a label.
    private func read(_ picture: Data) async {
        guard let text = await Self.code(in: picture) else { return tell(tr("Chưa đọc được mã trong ảnh. Hãy chụp gần, rõ và đủ sáng hơn.")) }
        seen.remove(text) // chosen on purpose, also when it is the same again
        take(text)
    }

    /// Vision first. Where it finds nothing (never anything on a simulator), Core Image's reader has a second look.
    @concurrent private nonisolated static func code(in picture: Data) async -> String? {
        var request = DetectBarcodesRequest()
        request.symbologies = [.qr]
        if let text = try? await request.perform(on: picture).compactMap(\.payloadString).first { return text }
        guard let image = CIImage(data: picture) else { return nil }
        let codes = CIDetector(ofType: CIDetectorTypeQRCode, context: nil, options: [CIDetectorAccuracy: CIDetectorAccuracyHigh])?.features(in: image) ?? []
        return codes.lazy.compactMap { ($0 as? CIQRCodeFeature)?.messageString }.first
    }

    private func take(_ text: String) {
        guard seen.insert(text).inserted else { return }
        told = nil
        let tag = Tag(text)
        tags.insert(tag, at: 0)
        send(tag)
    }

    /// Each call tries one password at most, and only a tap sends another.
    private func send(_ tag: Tag, url: String = "", password: String = "", new: Bool = false) {
        (tag.busy, tag.failed) = (true, nil)
        Task {
            do {
                let answer: Answer = try await api.send("POST", "/api/cameras/label", Ask(text: tag.text, url: url, password: password, new: new))
                (tag.answer, tag.password) = (answer, "")
                if answer.state == "unknown" { tags.removeAll { $0 === tag }; tell(answer.message) } else { AccessibilityNotification.Announcement("\(answer.name). \(answer.message)").post() }
            } catch { tag.failed = error.localizedDescription }
            tag.busy = false
        }
    }

    private func tell(_ text: String) {
        told = text
        AccessibilityNotification.Announcement(text).post()
    }

    private func light(_ on: Bool) {
        guard let lamp = AVCaptureDevice.default(for: .video), (try? lamp.lockForConfiguration()) != nil else { return }
        defer { lamp.unlockForConfiguration() }
        lamp.torchMode = on ? .on : .off
        lit = on
    }
}

/// Apple's own reader, looking for QR codes until it leaves the screen.
private struct LabelScanner: UIViewControllerRepresentable {
    var found: (String) -> Void

    func makeCoordinator() -> Reader { Reader(found) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])], qualityLevel: .accurate, isHighlightingEnabled: true)
        scanner.delegate = context.coordinator
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context _: Context) { if !scanner.isScanning { try? scanner.startScanning() } }

    static func dismantleUIViewController(_ scanner: DataScannerViewController, coordinator _: Reader) { scanner.stopScanning() }

    final class Reader: NSObject, DataScannerViewControllerDelegate {
        let found: (String) -> Void
        init(_ found: @escaping (String) -> Void) { self.found = found }

        func dataScanner(_: DataScannerViewController, didAdd items: [RecognizedItem], allItems _: [RecognizedItem]) { read(items) }
        func dataScanner(_: DataScannerViewController, didUpdate items: [RecognizedItem], allItems _: [RecognizedItem]) { read(items) } // the text can come later than the frame

        private func read(_ items: [RecognizedItem]) {
            for case .barcode(let code) in items { if let text = code.payloadStringValue { found(text) } }
        }
    }
}
