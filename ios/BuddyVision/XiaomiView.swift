import SwiftUI

nonisolated struct Xiaomi: Codable {
    nonisolated struct Account: Codable, Identifiable {
        var id: String
        var failed: Bool // Xiaomi asks to sign in again, or can't be reached
        var cameras: [Device]
    }

    nonisolated struct Device: Codable, Identifiable {
        var cameraId: String // empty when it is not in the app yet
        var did, name, model, address: String
        var id: String { did }
    }

    var possible: Bool // the server has the part that reads them
    var accounts: [Account]
}

/// Cameras that only work through the maker's account. Signing in takes up to three steps, and which ones is up to Xiaomi.
struct XiaomiView: View {
    let api: API
    @State private var now: Xiaomi?
    @State private var step: Step?
    @State private var username = ""
    @State private var password = ""
    @State private var answer = ""
    @State private var adding: String? // the camera on its way in
    @State private var removing: Xiaomi.Account?
    @State private var busy = false
    @State private var error: Error?

    nonisolated private struct Step: Decodable {
        var step: String // account, captcha, verify or done
        var captcha: Data?
        var sentTo: String?
    }

    var body: some View {
        SoftForm {
            if let step { login(step) } else if let now {
                if !now.possible { Text("Máy chủ này chưa có phần đọc camera Xiaomi. Hãy cập nhật Buddy Vision.") } else {
                    ForEach(now.accounts) { cameras($0) }
                    Button("Đăng nhập tài khoản khác") { step = Step(step: "account") }.disabled(busy)
                }
            } else {
                Section { LoadingOrRetry { await load() } } footer: { Text("Đang hỏi Xiaomi") }
            }
        }
        .navigationTitle("Xiaomi, IMILAB").navigationBarTitleDisplayMode(.inline).tip("xiaomi")
        .confirmationDialog("Gỡ tài khoản Xiaomi này?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { account in
            Button("Gỡ", role: .destructive) { run { try await api.perform("DELETE", "/api/xiaomi/\(account.id)"); await load() } }
        } message: { _ in Text("Các camera Xiaomi đã thêm bằng tài khoản này sẽ mất hình.") }
        .errorAlert($error)
        .task { await load() }
    }

    @ViewBuilder
    private func login(_ step: Step) -> some View {
        Section {
            switch step.step {
            case "captcha":
                if let picture = step.captcha.flatMap(UIImage.init(data:)) { Image(uiImage: picture).resizable().scaledToFit().frame(maxHeight: 120).accessibilityLabel("Hình có chữ của Xiaomi") }
                TextField("Nhập chữ trong hình", text: $answer).textInputAutocapitalization(.never).autocorrectionDisabled()
            case "verify":
                Text("Mã Xiaomi vừa gửi tới \(step.sentTo ?? "")")
                TextField("Mã xác nhận", text: $answer).keyboardType(.numberPad).textContentType(.oneTimeCode)
            default:
                TextField("Số điện thoại, email hoặc mã tài khoản", text: $username).textContentType(.username).textInputAutocapitalization(.never).autocorrectionDisabled()
                SecureField("Mật khẩu", text: $password).textContentType(.password)
            }
            GoButton(title: step.step == "account" ? "Đăng nhập Xiaomi" : "Tiếp tục", busy: busy) { send(step) }
                .disabled(busy || (step.step == "account" ? username.isEmpty || password.isEmpty : answer.isEmpty))
            if step.step != "account" || now?.accounts.isEmpty == false { Button("Huỷ") { leave() }.disabled(busy) }
        } footer: { if step.step == "account" { Text("Dùng tài khoản của app Xiaomi Home. Máy chủ không giữ mật khẩu, chỉ giữ khoá mà Xiaomi cấp, ở dạng mã hoá.") } }
    }

    private func cameras(_ account: Xiaomi.Account) -> some View {
        Section {
            if account.failed { Label("Chưa đọc được danh sách camera. Hãy đăng nhập lại.", systemImage: "exclamationmark.triangle") } else if account.cameras.isEmpty { Text("Tài khoản này không có camera nào.") }
            ForEach(account.cameras) { camera in
                HStack {
                    VStack(alignment: .leading) {
                        Text(camera.name)
                        Text(verbatim: [camera.model, camera.address].filter { !$0.isEmpty }.joined(separator: ", ")).font(.subheadline).foregroundStyle(Color.muted)
                    }
                    Spacer()
                    if !camera.cameraId.isEmpty { Text("Đã thêm").font(.subheadline).foregroundStyle(Color.muted) } else if adding == camera.did { ProgressView() } else {
                        Button("Thêm") { add(camera, account) }.buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44).disabled(busy).accessibilityLabel("Thêm \(camera.name)")
                    }
                }
            }
            Button("Gỡ tài khoản này", role: .destructive) { removing = account }.disabled(busy).removes()
        } header: { Text("Tài khoản \(account.id)") }
    }

    private func leave() {
        answer = ""
        step = now?.accounts.isEmpty == false ? nil : Step(step: "account")
    }

    private func load() async {
        do {
            let fresh: Xiaomi = try await api.get("/api/xiaomi")
            now = fresh
            step = fresh.possible && fresh.accounts.isEmpty ? Step(step: "account") : nil
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func send(_ now: Step) {
        run {
            let body = switch now.step {
            case "captcha": ["captcha": answer]
            case "verify": ["verify": answer]
            default: ["username": username, "password": password]
            }
            answer = ""
            do {
                let next: Step = try await api.send("POST", "/api/xiaomi/login", body)
                password = ""
                if next.step == "done" { await load() } else { step = next }
            } catch {
                if now.step != "account" { step = Step(step: "account") } // Xiaomi wants it from the start
                throw error
            }
        }
    }

    private func add(_ camera: Xiaomi.Device, _ account: Xiaomi.Account) {
        adding = camera.did
        run {
            defer { adding = nil }
            try await api.perform("POST", "/api/xiaomi/cameras", ["account": account.id, "did": camera.did])
            await load()
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        hideKeyboard()
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
        }
    }
}
