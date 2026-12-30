import SwiftUI

/// Where alerts go besides the phones: an email list, a Teams channel, a Discord channel.
nonisolated struct Channels: Codable {
    nonisolated struct Channel: Codable, Identifiable {
        var kind: String // email, teams, discord
        var on: Bool
        var target: String // empty when not set up; a webhook comes shortened, because it works as a password
        var sentAt: Int
        var error: String
        var id: String { kind }
        var name: String { ["teams": "Microsoft Teams", "discord": "Discord"][kind] ?? "Email" }
        var symbol: String { kind == "email" ? "envelope" : "bubble.left.and.bubble.right" }
    }

    nonisolated struct Mail: Codable, Equatable {
        var source: String // "app": entered here, "server": in the server's configuration, "": none
        var server, user, from: String
        var spare: String? // "server": what is used once the mailbox kept here is removed
    }

    var channels: [Channel]
    var mail: Mail
}

struct ChannelsView: View {
    let api: API
    @State private var setup: Channels?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let setup {
                Section {
                    ForEach(setup.channels) { channel in
                        NavigationLink { ChannelView(api: api, channel: channel, mail: setup.mail) } label: {
                            Label { Text(verbatim: channel.name); Text(state(channel)) } icon: { Image(systemName: channel.symbol) }
                        }
                    }
                } footer: {
                    Text("Ai đọc được kênh sẽ thấy cảnh báo của mọi camera. Hãy chọn kênh riêng của nhà.")
                }
                Section {
                    NavigationLink { MailboxView(api: api, mail: setup.mail, lone: lone(setup)) } label: {
                        Label {
                            Text("Hộp thư gửi")
                            Text(setup.mail.source.isEmpty ? tr("Chưa thiết lập") : setup.mail.from.isEmpty ? setup.mail.server : setup.mail.from)
                        } icon: { Image(systemName: "tray.and.arrow.up") }
                    }
                } footer: {
                    Text("Có hộp thư thì người trong nhà cũng đăng nhập được bằng mã gửi qua email.")
                }
            } else {
                LoadingOrRetry { await load() }
            }
        }
        .navigationTitle("Kênh cảnh báo").navigationBarTitleDisplayMode(.inline).tip("channels")
        .onAppear { Task { await load() } } // also after coming back from a channel
        .refreshable { await load() }
        .errorAlert($error)
    }

    private func lone(_ setup: Channels) -> Bool { setup.channels.contains { $0.kind == "email" && $0.target.isEmpty } }

    private func state(_ channel: Channels.Channel) -> String {
        if channel.target.isEmpty { return tr("Chưa thiết lập") }
        if channel.on, !channel.error.isEmpty { return tr("Không tới nơi") }
        return channel.on ? tr("Đang bật") : tr("Đang tắt")
    }

    private func load() async {
        do { setup = try await api.get("/api/channels") } catch where !error.isCancellation { self.error = error } catch {}
    }
}

struct ChannelView: View {
    let api: API
    @State var channel: Channels.Channel
    let mail: Channels.Mail
    @State private var target = ""
    @State private var busy = false
    @State private var done: String?
    @State private var removing = false
    @State private var error: Error?

    private var email: Bool { channel.kind == "email" }
    private var ready: Bool { !email || !mail.source.isEmpty }

    var body: some View {
        SoftForm {
            if !channel.target.isEmpty {
                Section {
                    Toggle("Gửi cảnh báo tới đây", isOn: Binding(get: { channel.on }, set: { on in
                        run(nil) { try await api.perform("PUT", path, Change(target: "", on: on)) }
                    }))
                    LabeledContent("Địa chỉ nhận", value: channel.target)
                    if channel.sentAt > 0 { LabeledContent("Gửi gần nhất", value: Date(timeIntervalSince1970: TimeInterval(channel.sentAt)).formatted(.relative(presentation: .named))) }
                    if !channel.error.isEmpty { Label(channel.error, systemImage: "exclamationmark.triangle") }
                    Button("Gửi thử") { run(sent) { try await api.perform("POST", path + "/test") } }
                }
                .disabled(busy)
            }
            Section {
                if ready {
                    TextField(email ? "Địa chỉ nhận, cách nhau bằng dấu phẩy" : "Đường dẫn nhận tin của kênh (webhook URL)", text: $target, prompt: Text(verbatim: email ? "bo@example.com, me@example.com" : "https://"), axis: .vertical)
                        .keyboardType(email ? .emailAddress : .URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                    Button {
                        run(sent) {
                            try await api.perform("PUT", path, Change(target: target.trimmingCharacters(in: .whitespacesAndNewlines), on: true))
                            target = ""
                        }
                    } label: { Text("Gửi thử và lưu").frame(maxWidth: .infinity, minHeight: 30) }
                    .prominent()
                    .disabled(busy || target.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                } else {
                    NavigationLink("Thiết lập hộp thư gửi") { MailboxView(api: api, mail: mail, lone: channel.target.isEmpty) }
                }
                if busy { ProgressView("Đang gửi thử") }
                if let done { Label(done, systemImage: "checkmark.circle.fill") }
            } header: {
                Text(channel.target.isEmpty ? "Thiết lập" : "Đổi địa chỉ nhận")
            } footer: {
                switch channel.kind {
                case "teams": steps("Trong Teams, bấm dấu ba chấm cạnh tên kênh, chọn Workflows.", "Chọn mẫu Send webhook alerts to a channel rồi bấm Save.", "Sao chép địa chỉ hiện ra và dán vào đây.")
                case "discord": steps("Trong Discord, mở Edit Channel (hình bánh răng cạnh tên kênh), chọn Integrations.", "Chọn Webhooks, bấm New Webhook.", "Bấm Copy Webhook URL rồi dán vào đây.")
                default: Text("Địa chỉ nhận, cách nhau bằng dấu phẩy")
                }
            }
            if !channel.target.isEmpty { Button("Gỡ kênh", role: .destructive) { removing = true }.disabled(busy).removes() }
        }
        .navigationTitle(channel.name).navigationBarTitleDisplayMode(.inline)
        .keepsTyped(!target.isEmpty)
        .confirmationDialog("Gỡ \(channel.name)?", isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ kênh", role: .destructive) { run(nil) { try await api.perform("DELETE", path) } }
        } message: { Text("Cảnh báo không còn gửi tới đây.") }
        .errorAlert($error)
    }

    private func steps(_ list: LocalizedStringKey...) -> some View {
        VStack(alignment: .leading, spacing: 4) { ForEach(list.indices, id: \.self) { Text(verbatim: "\($0 + 1). ") + Text(list[$0]) } }
    }

    private var sent: String { tr("Đã gửi thử tới \(channel.name). Hãy mở xem tin đã tới chưa.") }
    fileprivate struct Change: Encodable { var target: String; var on: Bool }
    private var path: String { "/api/channels/\(channel.kind)" }

    private func run(_ success: String?, _ work: @escaping () async throws -> Void) {
        (busy, done) = (true, nil)
        hideKeyboard()
        Task {
            defer { busy = false }
            do { try await work(); done = success } catch { self.error = error }
            if let fresh: Channels = try? await api.get("/api/channels"), let same = fresh.channels.first(where: { $0.kind == channel.kind }) { channel = same }
        }
    }
}

/// The mailbox the server sends from.
struct MailboxView: View {
    let api: API
    @State var mail: Channels.Mail
    var lone = false // nobody gets alerts by email yet
    @State private var too = true
    @State private var original: Channels.Mail?
    @State private var password = ""
    @State private var to = ""
    @State private var busy = false
    @State private var saved = false
    @State private var removing = false
    @State private var error: Error?

    private static let services = [("smtp.gmail.com:587", "Gmail", "gmail.com"), ("smtp.mail.me.com:587", "iCloud", "icloud.com"), ("smtp.mail.yahoo.com:587", "Yahoo", "yahoo.com"),
                                   ("smtp.zoho.com:465", tr("Zoho Mail, cá nhân hoặc gói miễn phí"), "zohomail.com"), ("smtppro.zoho.com:465", tr("Zoho Mail, tên miền riêng gói trả phí"), "example.com")]
    private var example: String { "ten@" + (Self.services.first { $0.0 == mail.server }?.2 ?? "example.com") }
    private var service: String { Self.services.contains { $0.0 == mail.server } ? mail.server : "" }
    /// The services with a name need an account; the server keeps the old password only for the mailbox it belongs to.
    private var missing: Bool {
        let kept = original.map { !$0.user.isEmpty && $0.server == mail.server } ?? false
        return mail.server.isEmpty || to.isEmpty || (service.isEmpty ? mail.user.isEmpty && mail.from.isEmpty : mail.user.isEmpty || password.isEmpty && !kept)
    }

    var body: some View {
        SoftForm {
            Section {
                if mail.source == "server" { Label("Đang dùng hộp thư trong cấu hình máy chủ.", systemImage: "checkmark.circle") }
                Picker("Dịch vụ thư", selection: Binding(get: { service }, set: { mail.server = $0 })) {
                    ForEach(Self.services, id: \.0) { Text(verbatim: $0.1).tag($0.0) }
                    Text("Dịch vụ khác").tag("")
                }
                if service.isEmpty { field("Máy chủ thư và cổng", $mail.server, "mail.example.com:587", .URL) }
                field("Tên đăng nhập", $mail.user, example, .emailAddress)
                SecureField(mail.source == "app" ? "Mật khẩu (để trống nếu không đổi)" : "Mật khẩu", text: $password).frame(minHeight: 34)
                field("Địa chỉ gửi (nếu khác tên đăng nhập)", $mail.from, example, .emailAddress)
                field("Gửi thư thử tới", $to, "ten@gmail.com", .emailAddress)
                if lone { Toggle("Gửi luôn mọi cảnh báo tới địa chỉ nhận thư thử", isOn: $too) }
                Button {
                    run {
                        try await api.perform("PUT", "/api/mail", ["server": mail.server, "user": mail.user, "password": password, "from": mail.from.isEmpty ? mail.user : mail.from, "to": to].mapValues { $0.trimmingCharacters(in: .whitespaces) })
                        (password, saved, mail.source) = ("", true, "app")
                        original = mail
                        if lone, too { try await api.perform("PUT", "/api/channels/email", ChannelView.Change(target: to.trimmingCharacters(in: .whitespaces), on: true)); too = false }
                    }
                } label: { Text("Gửi thử và lưu").frame(maxWidth: .infinity, minHeight: 30) }
                .prominent()
                .disabled(busy || missing)
                if busy { ProgressView("Đang gửi thử") }
                if saved { Label("Đã lưu. Thư thử đã gửi tới \(to).", systemImage: "checkmark.circle.fill") }
                if mail.source == "app" { Button("Gỡ hộp thư", role: .destructive) { removing = true }.disabled(busy).removes() }
            } footer: {
                VStack(alignment: .leading, spacing: 8) {
                    if service.hasPrefix("smtp.gmail") {
                        Text("Gmail: bật Xác minh 2 bước cho tài khoản, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu.")
                        Link("Tạo mật khẩu ứng dụng", destination: URL(string: "https://myaccount.google.com/apppasswords")!)
                    } else if service.hasPrefix("smtp.mail.me") {
                        Text("iCloud: mở Đăng nhập và bảo mật, tạo mật khẩu dành riêng cho ứng dụng rồi dán vào ô Mật khẩu.")
                    } else if service.hasPrefix("smtp.mail.yahoo") {
                        Text("Yahoo: mở phần bảo mật của tài khoản, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu.")
                    } else if service.contains(".zoho.") {
                        Text("Zoho: nếu tài khoản bật xác minh 2 bước, tạo mật khẩu ứng dụng rồi dán vào ô Mật khẩu. Địa chỉ gửi phải thuộc tài khoản này.")
                        Link("Tạo mật khẩu ứng dụng", destination: URL(string: "https://accounts.zoho.com/home#security/app_password")!)
                        Text("Nếu Zoho ghi máy chủ khác cho tài khoản của bạn, chọn Dịch vụ khác rồi nhập máy chủ đó.")
                        Link("Xem máy chủ trong Zoho", destination: URL(string: "https://mail.zoho.com/zm/#settings/all/mailaccounts")!)
                    } else {
                        Text("Tìm máy chủ gửi thư (SMTP) trong phần trợ giúp của dịch vụ thư. Cổng thường là 587. Nếu dịch vụ có mật khẩu ứng dụng thì dùng mật khẩu đó.")
                    }
                    if !mail.source.isEmpty { Text("Hộp thư mới chỉ được lưu khi thư thử gửi đi được, nên mã đăng nhập không bị gián đoạn.") }
                }
            }
        }
        .navigationTitle("Hộp thư gửi").navigationBarTitleDisplayMode(.inline).tip("mailbox")
        .keepsTyped(original != nil && mail != original || !password.isEmpty)
        .onAppear { if original == nil { start() } }
        .confirmationDialog(Text(mail.spare == "server" ? "Gỡ hộp thư đã lưu ở đây?" : "Gỡ hộp thư?"), isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ hộp thư", role: .destructive) {
                run {
                    try await api.perform("DELETE", "/api/mail")
                    mail = try await (api.get("/api/channels") as Channels).mail
                    start()
                    saved = false
                }
            }
        } message: { Text(mail.spare == "server" ? "Cảnh báo qua email và mã đăng nhập sẽ dùng hộp thư trong cấu hình máy chủ." : "Cảnh báo qua email ngừng gửi, và không ai đăng nhập được bằng mã gửi qua email.") }
        .errorAlert($error)
    }

    private func start() {
        if mail.server.isEmpty { mail.server = Self.services[0].0 }
        original = mail
    }

    private func field(_ title: LocalizedStringKey, _ text: Binding<String>, _ example: String, _ keyboard: UIKeyboardType) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(.subheadline).foregroundStyle(Color.muted).accessibilityHidden(true)
            TextField(title, text: text, prompt: Text(verbatim: example)).keyboardType(keyboard).textInputAutocapitalization(.never).autocorrectionDisabled().frame(minHeight: 30)
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        (busy, saved) = (true, false)
        hideKeyboard()
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
        }
    }
}
