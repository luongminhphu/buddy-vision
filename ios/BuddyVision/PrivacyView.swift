import SwiftUI

// Riêng tư: an eye covers a camera for the whole household. The server holds the pictures back; this only asks for it and says so.

nonisolated struct Cover: Codable, Hashable {
    var since, until: Int // until 0: until somebody opens it
    var by: String
    var lens: Bool // the camera closed its own lens too

    var words: [String] { [by.isEmpty ? tr("Che \(when(since))") : tr("\(by) che \(when(since))")] + (until > 0 ? [tr("Tự mở lại \(when(until))")] : []) }

    private struct Ask: Encodable { var minutes: Int; var sure: Bool }
    private struct Got: Decodable { var `private`: Cover? }

    /// For so many minutes, or 0 until somebody opens it. Nil opens it now. `sure`: also when a child is looked after there.
    @MainActor static func put(_ api: API, _ camera: String, _ minutes: Int?, sure: Bool = false) async throws -> Cover? {
        let path = "/api/cameras/\(camera)/privacy"
        let got: Got = if let minutes { try await api.send("PUT", path, Ask(minutes: minutes, sure: sure)) } else { try await api.send("DELETE", path, [String: String]()) }
        if got.private != nil { Snapshot.last[camera] = nil }
        return got.private
    }
}

/// One press covers, another opens. Viewers only see how it is.
struct Eye: View {
    let api: API
    var camera: Camera
    var changed: (Cover?) -> Void
    @State private var busy = false
    @State private var asking: String?
    @State private var error: Error?

    var body: some View {
        let on = camera.private != nil
        Button { set(on ? nil : 0) } label: { Image(systemName: on ? "eye.slash" : "eye").frame(width: 44, height: 44).background(.regularMaterial, in: .circle) }
            .buttonStyle(.plain).disabled(busy)
            .accessibilityLabel("Che riêng tư \(camera.name)").accessibilityAddTraits(on ? .isSelected : [])
            .confirmationDialog("Che \(camera.name)?", isPresented: Binding(get: { asking != nil }, set: { if !$0 { asking = nil } }), titleVisibility: .visible, presenting: asking) { _ in
                Button("Vẫn che", role: .destructive) { set(0, sure: true) }
            } message: { Text($0) }
            .errorAlert($error)
    }

    private func set(_ minutes: Int?, sure: Bool = false) {
        busy = true
        Task {
            defer { busy = false }
            do { changed(try await Cover.put(api, camera.id, minutes, sure: sure)) } catch let error as APIError where error.code == "child_watch" { asking = error.message } catch { self.error = error }
        }
    }
}

/// In place of the picture.
struct CoveredPicture: View {
    var cover: Cover
    var large = false // the player, which is black

    var body: some View {
        VStack(spacing: 4) {
            Image(systemName: "eye.slash").font(large ? .title : .title3)
            if large { Text("Đang che riêng tư").font(.headline) }
            ForEach(cover.words, id: \.self) { Text($0).font(.footnote) }
        }
        .foregroundStyle(large ? Color.white : Color.muted).multilineTextAlignment(.center).minimumScaleFactor(0.7).padding(8)
    }
}

/// On the page of a covered camera: what that means, and when it opens by itself.
struct PrivacySection: View {
    let api: API
    var camera: Camera
    var cover: Cover
    var changed: (Cover?) -> Void
    @Environment(Session.self) private var session
    @State private var error: Error?

    var body: some View {
        Section {
            Text("Không ai xem được hình, không có sự kiện, và AI không nhìn camera này. Đoạn đang che cũng không xem lại được trong app.")
            Text(cover.lens ? "Camera cũng đã tự che ống kính." : "Camera hoặc đầu ghi có thể vẫn ghi hình. App chỉ chặn phần xem trong app.").foregroundStyle(Color.muted)
            if session.role != .viewer {
                Picker("Tự mở lại", selection: Binding(get: { cover.until > 0 ? -1 : 0 }, set: set)) {
                    if cover.until > 0 { Text("Lúc \(clock(cover.until))").tag(-1) }
                    Text("Tới khi có người mở").tag(0)
                    Text("Sau 30 phút").tag(30)
                    Text("Sau 1 giờ").tag(60)
                    Text("Sau 4 giờ").tag(240)
                    Text("Sau 8 giờ").tag(480)
                }
            }
        } header: { TipHeader("Riêng tư", "privacy") }
        .errorAlert($error)
    }

    private func set(_ minutes: Int) {
        guard minutes >= 0 else { return }
        Task { do { changed(try await Cover.put(api, camera.id, minutes)) } catch { self.error = error } }
    }
}
