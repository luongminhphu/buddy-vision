import SwiftUI

// Imou keeps person detection closed on the home network, so its own service switches it.

nonisolated struct Imou: Codable {
    nonisolated struct Device: Codable, Identifiable {
        var deviceId, deviceName: String
        var cameraId: String // empty when it is not known here
        var id: String { deviceId }
        var name: String { deviceName.isEmpty ? deviceId : deviceName }
    }
    var connected: Bool
    var appId: String
    var events: String // why people seen aren't told, empty when they are
    var error: String
    var cameras: [Device]
}

struct ImouView: View {
    let api: API
    @State private var now: Imou?
    @State private var cameras: [Camera] = []
    @State private var failed: String?
    @State private var busy = false
    @State private var removing = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let now {
                Section {
                    LabeledContent("Kết nối Imou", value: !now.connected ? tr("Chưa kết nối") : now.error.isEmpty ? tr("Đã kết nối") : tr("Không đọc được"))
                    if now.connected, now.error.isEmpty { LabeledContent("Báo khi thấy người", value: now.events.isEmpty ? tr("Đang nhận") : tr("Chưa nhận được")) }
                    if !(now.error + now.events).isEmpty { Label(now.error.isEmpty ? now.events : now.error, systemImage: "exclamationmark.triangle") }
                    NavigationLink(now.connected ? "Đổi kết nối" : "Kết nối một lần") { ImouForm(api: api, old: now) { await load() } }
                    if now.connected {
                        Button { run { try await api.perform("POST", "/api/imou/check") } } label: { if busy { ProgressView() } else { Text("Kiểm tra lại") } }.disabled(busy)
                    }
                } header: { TipHeader("Imou", "imou") } footer: {
                    Text("Để bật tắt nhận diện người trên camera Imou, biết khi camera thấy người và xem lại bản ghi trên thẻ nhớ. Hình trực tiếp vẫn đi trong mạng nhà, còn lệnh và bản ghi xem lại đi qua máy chủ của Imou.")
                }
                if now.connected, now.error.isEmpty {
                    Section {
                        if now.cameras.isEmpty { Text("Tài khoản Imou này không có camera nào. Hãy dùng đúng tài khoản của app Imou Life.") }
                        ForEach(now.cameras) { row($0, free: cameras.filter { camera in !now.cameras.contains { $0.cameraId == camera.id } }) }
                    }
                }
                if now.connected { Button("Gỡ kết nối", role: .destructive) { removing = true }.disabled(busy).removes() }
            }
        }
        .overlay {
            if now == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa tải được dữ liệu", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
                } else { ProgressView() }
            }
        }
        .navigationTitle("Imou").navigationBarTitleDisplayMode(.inline)
        .confirmationDialog("Gỡ kết nối Imou? Camera vẫn xem được, nhưng app không bật tắt được nhận diện người nữa.", isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ kết nối", role: .destructive) { run { try await api.perform("DELETE", "/api/imou") } }
        }
        .refreshable { await load() }
        .task { await load() }
        .errorAlert($error)
    }

    @ViewBuilder
    private func row(_ device: Imou.Device, free: [Camera]) -> some View {
        if let camera = cameras.first(where: { $0.id == device.cameraId }) {
            NavigationLink { CameraView(api: api, camera: camera, advanced: true) } label: { VStack(alignment: .leading) { Text(device.name); Text("Là camera \(camera.name)").font(.subheadline).foregroundStyle(Color.muted) } }
                .accessibilityHint("Mở Nâng cao")
        } else if device.cameraId.isEmpty, !free.isEmpty {
            Picker(selection: Binding(get: { "" }, set: { id in if !id.isEmpty { run { try await api.perform("PUT", "/api/imou/cameras", ["deviceId": device.deviceId, "cameraId": id]) } } })) {
                Text("Chọn camera").tag("")
                ForEach(free) { Text($0.name).tag($0.id) }
            } label: { Text(device.name); Text("Chưa biết là camera nào ở đây") }
            .disabled(busy)
        } else {
            VStack(alignment: .leading) { Text(device.name); Text("Chưa biết là camera nào ở đây").font(.subheadline).foregroundStyle(Color.muted) }
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
            await load()
        }
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            now = try await api.get("/api/imou")
            failed = nil
        } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }
}

private struct ImouForm: View {
    let api: API
    var old: Imou
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var appId: String
    @State private var secret = ""
    @State private var busy = false
    @State private var error: Error?

    init(api: API, old: Imou, done: @escaping () async -> Void) {
        (self.api, self.old, self.done) = (api, old, done)
        _appId = State(initialValue: old.appId)
    }

    var body: some View {
        SoftForm {
            Section {
                Steps(list: [tr("Mở trang của Imou, đăng nhập bằng đúng tài khoản của app Imou Life."), tr("Vào Control board, mở App Information. Chưa có ứng dụng nào thì tạo một cái."), tr("Chép App ID và App Secret vào đây.")])
                Link("Mở trang của Imou", destination: URL(string: "https://open.imoulife.com")!)
            }
            Section {
                TextField("App ID", text: $appId).textInputAutocapitalization(.never).autocorrectionDisabled()
                SecureField("App Secret", text: $secret).textContentType(.oneTimeCode) // else iOS may offer to save it as a password
                Button { save() } label: { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text("Thử và kết nối").frame(maxWidth: .infinity, minHeight: 30) } }
                    .prominent().disabled(busy || appId.isEmpty || secret.isEmpty)
            }
        }
        .navigationTitle("Kết nối Imou").navigationBarTitleDisplayMode(.inline).tip("imou")
        .keepsTyped(appId != old.appId || !secret.isEmpty)
        .errorAlert($error)
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform("PUT", "/api/imou", ["appId": appId, "secret": secret])
                await done()
                dismiss()
            } catch { self.error = error }
        }
    }
}
