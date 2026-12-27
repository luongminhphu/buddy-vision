import AuthenticationServices
import SwiftUI

/// Where the server also sends its backups, locked, so that they are left when the server itself is lost.
nonisolated struct Clouds: Codable {
    nonisolated struct Cloud: Codable, Identifiable {
        var kind, name: String // google, onedrive or s3
        var connected = false
        var account = ""
        var sentAt = 0 // 0 for never
        var fault = ""
        var reason = "" // the fault in words
        var ready = false // the settings of signing in can be used
        var clientId = "", redirect = "", address = "", bucket = ""
        var personal = false // OneDrive of a person, not of an organisation
        var id: String { kind }

        var state: String {
            guard connected else {
                return switch kind {
                case "google": tr("15 GB miễn phí. Bản sao nằm trong thư mục Buddy Vision.")
                case "onedrive": tr("5 GB miễn phí. Bản sao nằm trong thư mục Apps.")
                default: "Cloudflare R2, Backblaze B2, Amazon S3, Wasabi"
                }
            }
            return [account, sentAt > 0 ? tr("Đã gửi \(when(sentAt))") : tr("Chưa gửi bản nào")].filter { !$0.isEmpty }.joined(separator: ". ")
        }

        /// Google's own page for the project that the client ID belongs to.
        func google(_ page: String) -> URL {
            let project = clientId.contains("-") ? clientId.prefix { $0.isNumber } : ""
            return URL(string: "https://console.cloud.google.com/\(page)" + (project.isEmpty ? "" : "?project=\(project)"))!
        }
    }

    nonisolated struct File: Codable, Identifiable {
        var id, home: String // home is the address of the server that made it
        var mine: Bool // of this server
        var at, size: Int
    }

    var askCode: Bool
    var password: Bool
    var plan: Backups.Plan
    var clouds: [Cloud]
}

private struct DriveSwitch: View {
    var cloud: Clouds.Cloud
    var body: some View { Link("Bật Google Drive API", destination: cloud.google("apis/library/drive.googleapis.com")) }
}

struct CloudsView: View {
    let api: API
    @State private var now: Clouds?
    @State private var removing: Clouds.Cloud?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let now {
                let connected = now.clouds.contains(where: \.connected)
                Section {
                    Text("Theo lịch sao lưu, máy chủ gửi thêm một bản đã mã hoá lên đây và giữ cùng số bản. Máy chủ hỏng hẳn thì lấy lại từ đây.")
                    if connected, !now.plan.on { Label("Tự sao lưu đang tắt, nên cloud chỉ nhận bản mới khi bạn bấm gửi.", systemImage: "info.circle") }
                }
                ForEach(now.clouds) { row($0, now) }
                if connected, now.password {
                    Section { GoButton(title: "Gửi lên cloud ngay", busy: busy) { run { try await send() } }.disabled(busy) }
                }
                if connected, !now.password {
                    Section {
                        CloudPassword(api: api, known: false, askCode: now.askCode) { await load() }
                    } header: { Text("Bước cuối: đặt mật khẩu") } footer: { Text("Đang chuyển sang máy chủ mới? Hãy bấm Khôi phục ở trên trước, chưa cần đặt mật khẩu.") }
                }
                if now.password {
                    Section { DisclosureGroup("Đổi mật khẩu của bản sao trên cloud") { VStack(alignment: .leading, spacing: 12) { CloudPassword(api: api, known: true, askCode: now.askCode) { await load() } } } }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Bản sao lưu trên cloud").navigationBarTitleDisplayMode(.inline).tip("cloud")
        .refreshable { await load() }
        .confirmationDialog("Ngắt \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { cloud in
            Button("Ngắt", role: .destructive) { run { try await api.perform("DELETE", "/api/backups/clouds/\(cloud.kind)") } }
        } message: { _ in Text("Máy chủ không gửi bản mới lên đó nữa. Các bản đã gửi vẫn còn nguyên.") }
        .errorAlert($error)
        .onAppear { Task { await load() } } // also on the way back
    }

    private func row(_ cloud: Clouds.Cloud, _ now: Clouds) -> some View {
        Section {
            Label { Text(verbatim: cloud.name).font(.headline); Text(verbatim: cloud.state) } icon: { Image(systemName: cloud.kind == "s3" ? "externaldrive.connected.to.line.below" : "cloud") }
            if !cloud.fault.isEmpty { Label { Text(verbatim: cloud.reason) } icon: { Image(systemName: "exclamationmark.triangle") } }
            if cloud.fault == "api" { DriveSwitch(cloud: cloud) }
            if cloud.connected {
                NavigationLink("Khôi phục") { CloudFiles(api: api, cloud: cloud, known: now.password, askCode: now.askCode) }.accessibilityLabel("Khôi phục từ \(cloud.name)")
            }
            NavigationLink(cloud.connected ? "Kết nối lại" : "Kết nối ngay") { CloudForm(api: api, cloud: cloud, askCode: now.askCode) }
                .accessibilityLabel(cloud.connected ? "Kết nối lại \(cloud.name)" : "Kết nối \(cloud.name)")
            if cloud.connected { Button("Ngắt", role: .destructive) { removing = cloud }.removes().disabled(busy).accessibilityLabel("Ngắt \(cloud.name)") }
        }
    }

    /// The server also says it is done when a place refused. How each went is in the list.
    private func send() async throws { try await api.perform("POST", "/api/backups/clouds") }

    private func load() async {
        do { now = try await api.get("/api/backups/clouds") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}

/// The only thing that opens these backups when the server is gone. The first one sends a backup at once.
private struct CloudPassword: View {
    let api: API
    var known: Bool
    var askCode: Bool
    var done: () async -> Void
    @State private var password = ""
    @State private var again = ""
    @State private var code = ""
    @State private var busy = false
    @State private var saved = false
    @State private var error: Error?

    var body: some View {
        Text("Ghi mật khẩu này ra giấy hoặc lưu trong trình quản lý mật khẩu. Khi máy chủ hỏng, đây là thứ duy nhất mở được bản sao lưu.")
        if known { Text("Các bản đã gửi vẫn dùng mật khẩu cũ.") }
        SecureField("Mật khẩu cho bản sao trên cloud", text: $password).textContentType(.newPassword).frame(minHeight: 34)
        SecureField("Nhập lại mật khẩu", text: $again).textContentType(.newPassword).frame(minHeight: 34)
        Text("Ít nhất 10 ký tự.").font(.subheadline).foregroundStyle(Color.muted)
        if askCode { CodeField(code: $code) }
        GoButton(title: known ? "Đổi mật khẩu" : "Lưu và gửi bản đầu tiên", busy: busy, action: save).disabled(busy || password.count < 10 || again.isEmpty || askCode && code.isEmpty)
            .errorAlert($error)
        if saved { Label("Đã lưu mật khẩu", systemImage: "checkmark.circle.fill") }
    }

    private func save() {
        guard password == again else { return error = APIError(code: "password", message: tr("Hai mật khẩu chưa giống nhau.")) }
        (busy, saved) = (true, false)
        hideKeyboard()
        Task {
            defer { busy = false }
            do {
                try await api.perform("PUT", "/api/backups/clouds/password", ["password": password, "code": code])
                (password, again, code, saved) = ("", "", "", true)
                if !known { try await api.perform("POST", "/api/backups/clouds") }
            } catch { self.error = error }
            if saved { await done() }
        }
    }
}

private struct CloudFiles: View {
    let api: API
    var cloud: Clouds.Cloud
    var known: Bool // the server has a password to try
    var askCode: Bool
    @State private var files: [Clouds.File]?
    @State private var failed: String?
    @State private var restoring: Clouds.File?

    var body: some View {
        SoftForm {
            if let files {
                if files.isEmpty { Text("Chưa có bản nào.").foregroundStyle(Color.muted) }
                ForEach(files) { file in
                    HStack {
                        VStack(alignment: .leading) {
                            Text(Date(timeIntervalSince1970: TimeInterval(file.at)).formatted(date: .abbreviated, time: .shortened))
                            Text(verbatim: Int64(file.size).formatted(.byteCount(style: .file)) + (file.mine ? "" : ", " + tr("từ máy chủ \(file.home)"))).font(.subheadline).foregroundStyle(Color.muted)
                        }
                        Spacer()
                        Button("Khôi phục") { restoring = file }.buttonStyle(.borderless).frame(minHeight: 44).accessibilityLabel("Khôi phục bản \(when(file.at))")
                    }
                }
            } else if let failed {
                Label(failed, systemImage: "exclamationmark.triangle")
                Button("Thử lại") { self.failed = nil; Task { await load() } }
            } else { ProgressView().frame(maxWidth: .infinity) }
        }
        .navigationTitle("Bản sao trên \(cloud.name)").navigationBarTitleDisplayMode(.inline)
        .sheet(item: $restoring) { RestoreForm(api: api, saved: nil, cloud: (cloud.kind, $0, known), askCode: askCode) }
        .task { await load() }
    }

    private func load() async {
        do { files = try await api.get("/api/backups/clouds/\(cloud.kind)/files") } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }
}

private struct CloudForm: View {
    let api: API
    var cloud: Clouds.Cloud
    var askCode: Bool
    @State private var give = Settings()
    @State private var original: Settings?
    @State private var busy = false
    @State private var error: Error?
    @Environment(\.dismiss) private var dismiss
    @Environment(\.webAuthenticationSession) private var browser

    nonisolated private struct Settings: Encodable, Equatable {
        var clientId = "", secret = "", address = "", bucket = "", code = ""
        var personal = false
    }

    private var known: Bool { cloud.connected && (cloud.kind != "onedrive" || cloud.personal) } // its secret can stay
    /// Google and an organisation's Microsoft can go by the settings of signing in.
    private var shared: Bool { cloud.kind == "google" ? cloud.ready : cloud.kind == "onedrive" && !give.personal }

    var body: some View {
        SoftForm {
            switch cloud.kind {
            case "google": google
            case "onedrive": onedrive
            default: s3
            }
            if !shared || cloud.ready {
                Section {
                    if askCode { CodeField(code: $give.code) }
                    GoButton(title: cloud.kind == "s3" ? "Thử và lưu" : "Mở \(cloud.name) để cho phép", busy: busy, action: connect)
                        .disabled(busy || askCode && give.code.isEmpty || !shared && (give.clientId.isEmpty || !known && give.secret.isEmpty) || cloud.kind == "s3" && give.address.isEmpty)
                }
            }
        }
        .navigationTitle("Kết nối \(cloud.name)").navigationBarTitleDisplayMode(.inline)
        .keepsTyped(original != nil && give != original)
        .onAppear {
            guard original == nil else { return }
            give = Settings(clientId: cloud.kind == "onedrive" && !cloud.personal || shared ? "" : cloud.clientId, address: cloud.address, bucket: cloud.bucket,
                            personal: cloud.kind == "onedrive" && (cloud.connected ? cloud.personal : !cloud.ready))
            original = give
        }
        .errorAlert($error)
    }

    @ViewBuilder
    private var google: some View {
        let publish = tr("Ở trang Audience, nếu thấy Testing thì bấm Publish app. Nếu không, Google ngắt kết nối sau 7 ngày.")
        if cloud.ready {
            Section {
                Text("Buddy Vision chỉ thấy những file do chính nó tạo, không đọc được file khác trong Drive của bạn.")
                Steps(list: [tr("Lần đầu, bấm nút dưới đây rồi bấm Enable ở trang của Google."), publish]).font(.subheadline)
                DriveSwitch(cloud: cloud)
                Link("Mở trang Audience", destination: cloud.google("auth/audience"))
            }
        } else {
            Section {
                address
                Link("Mở trang của Google", destination: URL(string: "https://console.cloud.google.com/auth/clients")!)
                DriveSwitch(cloud: cloud)
                Steps(list: [tr("Bấm Create client, chọn loại Web application. Lần đầu, Google hỏi thêm tên app và email của bạn."), tr("Dán địa chỉ ở trên vào Authorized redirect URIs, rồi bấm Create."), tr("Sao chép Client ID và Client secret vào đây."),
                             tr("Bấm Bật Google Drive API rồi bấm Enable."), publish]).font(.subheadline)
            }
            Section { field("Client ID", $give.clientId); secret("Client secret") }
        }
    }

    @ViewBuilder
    private var onedrive: some View {
        Section {
            Text("Buddy Vision chỉ dùng thư mục riêng của nó, không đọc được file khác trong OneDrive của bạn.")
            Picker("Loại tài khoản", selection: $give.personal) {
                Text("Cá nhân (Outlook, Hotmail)").tag(true)
                Text("Công ty, trường học").tag(false)
            }
        }
        if give.personal {
            Section {
                address
                Link("Mở trang của Microsoft", destination: URL(string: "https://entra.microsoft.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade")!)
                Steps(list: [tr("Bấm New registration. Ở Supported account types, chọn Personal Microsoft accounts."), tr("Ở Redirect URI, chọn Web rồi dán địa chỉ ở trên."), tr("Ở trang Overview, sao chép Application (client) ID vào đây."),
                             tr("Vào Certificates & secrets, bấm New client secret, rồi sao chép cột Value.")]).font(.subheadline)
            }
            Section { field("Client ID", $give.clientId); secret("Client secret") }
        } else if cloud.ready {
            Section { Text("Dùng chung cài đặt với Đăng nhập Microsoft. Microsoft có thể hỏi quản trị viên của công ty.") }
        } else {
            Section {
                Text("Hãy thiết lập Đăng nhập Microsoft trước, rồi quay lại đây.")
                NavigationLink("Mở Đăng nhập Microsoft") { SignInsView(api: api) }
            }
        }
    }

    @ViewBuilder
    private var s3: some View {
        Section {
            Steps(list: [tr("Tạo một bucket riêng, không công khai, ở nơi bạn chọn."), tr("Tạo một khoá (API token) có quyền đọc, ghi và xoá trong bucket đó."), tr("Sao chép địa chỉ S3 và khoá vào đây.")]).font(.subheadline)
            Link("Mở Cloudflare R2", destination: URL(string: "https://dash.cloudflare.com/?to=/:account/r2/overview")!)
            Link("Mở Backblaze B2", destination: URL(string: "https://secure.backblaze.com/b2_buckets.htm")!)
        }
        Section {
            field(tr("Địa chỉ S3 (endpoint)"), $give.address, prompt: "https://….r2.cloudflarestorage.com/ten-bucket").keyboardType(.URL)
            field(tr("Tên bucket"), $give.bucket, prompt: tr("Để trống nếu địa chỉ đã có."))
            field("Access key", $give.clientId)
            secret("Secret key")
        }
    }

    @ViewBuilder
    private var address: some View {
        Text("Địa chỉ cần dán vào trang đó (redirect URI):")
        Text(verbatim: cloud.redirect).font(.subheadline.monospaced()).textSelection(.enabled)
        CopyButton(title: "Sao chép địa chỉ", text: cloud.redirect)
    }

    private func field(_ title: String, _ text: Binding<String>, prompt: String = "") -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: title).font(.subheadline).foregroundStyle(Color.muted).accessibilityHidden(true)
            TextField(text: text, prompt: Text(verbatim: prompt)) { Text(verbatim: title) }.textInputAutocapitalization(.never).autocorrectionDisabled().frame(minHeight: 30)
        }
    }

    private func secret(_ title: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: title).font(.subheadline).foregroundStyle(Color.muted).accessibilityHidden(true)
            SecureField(text: $give.secret, prompt: known ? Text("Để trống nếu không đổi.") : nil) { Text(verbatim: title) }.frame(minHeight: 30)
        }
    }

    /// S3 is tried and saved at once. Google and Microsoft first ask the person on a page of their own.
    private func connect() {
        busy = true
        hideKeyboard()
        Task {
            defer { busy = false }
            do {
                var sent = give
                if shared { (sent.clientId, sent.secret) = ("", "") }
                let answer = try await api.data("POST", "/api/backups/clouds/\(cloud.kind)/connect", JSONEncoder().encode(sent))
                if cloud.kind != "s3", api.demo == nil {
                    guard let page = try? JSONDecoder().decode([String: String].self, from: answer), let path = page["url"], let url = URL(string: "\(path)&lang=\(appLanguage)", relativeTo: api.base) else { throw URLError(.badURL) }
                    let back = try await browser.authenticate(using: url.absoluteURL, callbackURLScheme: "buddyvision", preferredBrowserSession: nil)
                    guard URLComponents(url: back, resolvingAgainstBaseURL: false)?.queryItems?.contains(where: { $0.name == "saved" && $0.value == "cloud" }) == true else {
                        throw APIError(code: "cloud", message: tr("Chưa kết nối được. Hãy thử lại."))
                    }
                }
                original = give // nothing to lose on the way back
                dismiss()
            } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin {} catch { self.error = error }
        }
    }
}
