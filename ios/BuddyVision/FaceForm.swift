import SwiftUI

/// Taking the pictures a face is remembered by: a regular's at the counter, somebody's of the household in Người và vật quen.
struct FaceForm: View {
    let api: API
    var name: String
    @State var faces: Int // pictures taken
    var path: String
    var help: String
    var consents: [(value: String, words: String)] // one of them has to be ticked before the first picture
    var notes: [String]
    var loses: String // what taking it back means
    var seen: [Int] = [] // pictures of cameras that may do, once somebody looked at them
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var agreed = ""
    @State private var dropped: Set<Int> = []
    @State private var shooting = false
    @State private var removing = false
    @State private var alike: Alike? // too much like somebody else: asked before it is kept
    @State private var busy = false
    @State private var error: Error?

    private struct Alike { var message, query: String; var jpeg: Data? }
    private nonisolated struct Got: Decodable { var faces: Int }

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    Text(faces == 0 ? tr("Chưa đăng ký khuôn mặt.") : tr("Đã có \(String(faces)) ảnh. \(faces < 3 ? tr("Nên có 3 ảnh: nhìn thẳng, hơi nghiêng trái, hơi nghiêng phải.") : tr("Vậy là đủ."))"))
                    if faces == 0, !seen.isEmpty {
                        VStack(alignment: .leading, spacing: 12) {
                            Text("Ảnh từ camera. Bỏ chọn ảnh không phải \(name) hoặc không thấy mặt.")
                            LazyVGrid(columns: [GridItem(.adaptive(minimum: 84), spacing: 12)], spacing: 12) { ForEach(Array(seen.enumerated()), id: \.element) { pick($0.element, $0.offset + 1) } }
                        }
                    }
                    if faces == 0 {
                        ForEach(consents, id: \.value) { one in
                            Toggle(isOn: Binding(get: { agreed == one.value }, set: { agreed = $0 ? one.value : "" })) { Text(one.words).font(.subheadline) }
                        }
                    }
                    if faces == 0, !seen.isEmpty {
                        GoButton(title: "Nhớ từ ảnh này", busy: busy) { keep("pictures=" + seen.filter { !dropped.contains($0) }.map(String.init).joined(separator: "+"), nil) }.disabled(locked || dropped.count == seen.count)
                        Button("Chụp khuôn mặt", systemImage: "camera") { shooting = true }.disabled(locked)
                    } else { GoButton(title: "Chụp khuôn mặt", busy: busy) { shooting = true }.disabled(locked) }
                } footer: { VStack(alignment: .leading, spacing: 8) { ForEach(notes, id: \.self) { Text($0) } } }
                if faces > 0 { Button("Xoá khuôn mặt", role: .destructive) { removing = true }.disabled(busy).removes() }
            }
            .navigationTitle("Khuôn mặt của \(name)").navigationBarTitleDisplayMode(.inline).tip(help)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .fullScreenCover(isPresented: $shooting) { Shutter { picture in shooting = false; if let picture { send(picture) } }.ignoresSafeArea() }
            .confirmationDialog("Xoá khuôn mặt của \(name)?", isPresented: $removing, titleVisibility: .visible) {
                Button("Xoá", role: .destructive) { run { try await api.perform("DELETE", path); (faces, agreed) = (0, "") } }
            } message: { Text(loses) }
            .confirmationDialog("Đây đúng là \(name)?", isPresented: Binding(get: { alike != nil }, set: { if !$0 { alike = nil } }), titleVisibility: .visible, presenting: alike) { one in
                Button("Đúng, là người khác") { post(one.query + "&other=1", one.jpeg) }
            } message: { Text(verbatim: "\($0.message) \(tr("Nếu là hai người khác nhau, app nhớ cả hai và hỏi lại khi chưa chắc."))") }
            .errorAlert($error)
        }
    }

    private func pick(_ id: Int, _ number: Int) -> some View {
        let on = !dropped.contains(id)
        return Button { if on { dropped.insert(id) } else { dropped.remove(id) } } label: {
            PersonPicture(api: api, id: id).frame(height: 112).clipShape(.rect(cornerRadius: 10))
                .overlay { RoundedRectangle(cornerRadius: 10).strokeBorder(on ? AnyShapeStyle(.tint) : AnyShapeStyle(.clear), lineWidth: 3) }
                .overlay(alignment: .topTrailing) { Image(systemName: on ? "checkmark.circle.fill" : "circle").font(.title2).symbolRenderingMode(.palette).foregroundStyle(.white, on ? AnyShapeStyle(.tint) : AnyShapeStyle(.white)).shadow(radius: 2).padding(6) }
                .opacity(on ? 1 : 0.6)
        }
        .buttonStyle(.plain).accessibilityLabel("Ảnh \(String(number))").accessibilityAddTraits(on ? .isSelected : [])
    }

    private var locked: Bool { busy || faces == 0 && agreed.isEmpty }

    private func send(_ picture: UIImage) {
        let scale = min(1, 1600 / max(picture.size.width, picture.size.height, 1))
        let size = CGSize(width: picture.size.width * scale, height: picture.size.height * scale), format = UIGraphicsImageRendererFormat()
        format.scale = 1
        keep("", UIGraphicsImageRenderer(size: size, format: format).jpegData(withCompressionQuality: 0.9) { _ in picture.draw(in: CGRect(origin: .zero, size: size)) })
    }

    private func keep(_ query: String, _ jpeg: Data?) {
        post([query, faces == 0 ? "agreed=\(agreed)" : ""].filter { !$0.isEmpty }.joined(separator: "&"), jpeg)
    }

    private func post(_ query: String, _ jpeg: Data?) {
        run {
            do { faces = try JSONDecoder().decode(Got.self, from: await api.data("POST", path + "?" + query, jpeg)).faces } catch let error as APIError where error.code == "looks_like" {
                alike = Alike(message: error.message, query: query, jpeg: jpeg)
            }
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work(); await done() } catch { self.error = error }
        }
    }
}

/// The front camera, for one picture that is not kept on the phone. Without a camera, a picture from the library.
private struct Shutter: UIViewControllerRepresentable {
    var done: (UIImage?) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(done: done) }
    func updateUIViewController(_: UIImagePickerController, context _: Context) {}
    func makeUIViewController(context: Context) -> UIImagePickerController {
        let picker = UIImagePickerController()
        if UIImagePickerController.isSourceTypeAvailable(.camera) {
            picker.sourceType = .camera
            if UIImagePickerController.isCameraDeviceAvailable(.front) { picker.cameraDevice = .front }
        }
        picker.delegate = context.coordinator
        return picker
    }

    final class Coordinator: NSObject, UIImagePickerControllerDelegate, UINavigationControllerDelegate {
        let done: (UIImage?) -> Void
        init(done: @escaping (UIImage?) -> Void) { self.done = done }
        func imagePickerController(_: UIImagePickerController, didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]) { done(info[.originalImage] as? UIImage) }
        func imagePickerControllerDidCancel(_: UIImagePickerController) { done(nil) }
    }
}
