import SwiftUI

/// A menu of pages, so that more kinds of settings fit later.
struct SettingsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var address: PublicAddress?
    @State private var noAddress = false
    @State private var newVersion = false
    @State private var rhythm = false

    var body: some View {
        NavigationStack {
            SoftForm {
                Section("Cá nhân hoá") {
                    link("Giao diện", "paintpalette", "Ngôn ngữ, sáng tối, logo và màu") { LookView() }
                    link("Sắp xếp", "arrow.up.arrow.down", "Thứ tự và ẩn hiện các mục") { ArrangeView(api: api) }
                    link("Thông báo", "bell", "Bật, tắt trên iPhone này") { NotificationsView(api: api) }
                    link("Tài khoản", "person.crop.circle", "Khoá ứng dụng, passkey, đăng xuất") { AccountView(api: api) }
                }
                if session.role == .admin {
                    Section("Các nhà và thiết bị") {
                        link("Nhà từ xa", "building.2", "Camera ở nhà khác, qua thiết bị Spoke") { SpokesView(api: api) }
                        link("Quy tắc cho các nhà", "checkmark.shield", "Đặt một lần cho mọi nhà từ xa") { HomeRulesView(api: api) }
                        link("Đèn, còi, khoá", "lightbulb", "Thiết bị nối vào camera") { GadgetsView(api: api) }
                        link("Giám sát camera", "waveform.path.ecg", "Tình trạng, băng thông từng camera") { MonitorView(api: api) }
                        link("Firmware camera", "arrow.up.circle", "Phiên bản đang chạy, bản mới, nâng cấp") { FirmwareView(api: api) }
                        link("Router", "wifi.router", "Lưu lượng, camera gửi tới nước nào") { RouterView(api: api) }
                    }
                }
                Section("Cảnh báo và tự động") {
                    link("Lời nhắc trong nhà", "shield", "Cửa, đèn, giao hàng, có người, mưa") { GuardView(api: api) }
                    link("Hoạt động thường nhật", "sun.max", rhythm ? "Đang bật" : "Để người thân yên tâm mỗi sáng") { RhythmView(api: api) }
                    if session.role == .admin {
                        link("Kênh cảnh báo", "paperplane", "Email, Teams và Discord") { ChannelsView(api: api) }
                    }
                    if session.role == .admin || !session.ai.isEmpty {
                        link("Dịch vụ AI", "sparkles", session.ai.isEmpty ? "Đang tắt" : session.user?.aiAllowed == true ? "Đang bật" : "Bạn chưa cho phép gửi hình") { AIView(api: api) }
                    }
                }
                if session.role == .admin {
                    Section("Mọi người") {
                        link("Người dùng", "person.2", "Vai trò và camera được xem") { UsersView(api: api) }
                        link("Hoạt động", "list.bullet.clipboard", "Ai đang xem, lịch sử 90 ngày") { ActivityView(api: api) }
                    }
                    Section("Máy chủ") {
                        link("Cập nhật", "server.rack", newVersion ? "Có bản mới" : "Cập nhật Buddy Vision bằng một nút") { UpdateView(api: api) }
                        link("Sao lưu và khôi phục", "externaldrive", "Tự sao lưu mỗi đêm, tải về, quay lại bản cũ") { BackupView(api: api) }
                        link("Đăng nhập Google, Microsoft", "person.badge.key", "Bật hoặc đổi các cách đăng nhập") { SignInsView(api: api) }
                        if noAddress { RetryRow(text: "Chưa đọc được tên miền") { await load() } }
                        if let address, !address.domain.isEmpty {
                            link("Tên miền và IP public", "globe", address.on ? "Đang tự cập nhật" : "Đang tắt") { AddressView(api: api, address: $address) }
                        }
                        link("Nhật ký lỗi", "exclamationmark.bubble", "Lỗi gần đây, sao chép để nhờ sửa") { ProblemsView(api: api) }
                        link("Chẩn đoán bằng Claude", "stethoscope", "Cho Claude đọc số liệu của app") { DiagnosisView(api: api) }
                    }
                }
            }
            .navigationTitle("Cài đặt")
            .toolbar { ThemeButton() }
            .task { if let now: Rhythm = try? await api.get("/api/rhythm") { rhythm = now.mine != nil } }
            .task { if session.role == .admin, !session.isDemo { await load() } } // the sample home has no domain
        }
    }

    private func load() async {
        if let update: ServerUpdate = try? await api.get("/api/update") { newVersion = update.isNew }
        do { address = try await api.get("/api/address"); noAddress = false } catch { noAddress = !error.isCancellation }
    }

    private func link(_ title: LocalizedStringKey, _ symbol: String, _ detail: LocalizedStringKey, @ViewBuilder to screen: () -> some View) -> some View {
        NavigationLink(destination: screen) {
            Label { Text(title); Text(detail) } icon: { Image(systemName: symbol) }
        }
    }
}

struct AccountView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(AppLock.self) private var lock
    @State private var leaving = false
    @State private var goingOut = false
    @State private var keys: Passkeys?
    @State private var removing: Passkeys.Key?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section {
                LabeledContent("Tên", value: session.user?.name ?? "")
                LabeledContent("Vai trò", value: session.role.label)
                if !session.isDemo { LabeledContent("Máy chủ", value: api.base.host() ?? "") }
            } footer: {
                VStack(alignment: .leading, spacing: 8) {
                    Text(session.role.detail)
                    Text("Admin có thể xem được lịch sử đăng nhập và hoạt động của người dùng")
                }
            }
            Section {
                Toggle(isOn: Binding(get: { lock.isOn }, set: { on in
                    Task { do { try await lock.set(on) } catch let error as APIError { self.error = error } catch {} } // cancelled: the switch stays
                })) { Label("Mở khoá bằng \(lock.method)", systemImage: "lock") }
            } footer: {
                Text("Hỏi mỗi khi bạn mở lại ứng dụng trên iPhone này. Bạn vẫn đăng nhập như cũ.")
            }
            if let keys, keys.possible {
                Section {
                    ForEach(keys.passkeys) { key in
                        HStack {
                            VStack(alignment: .leading) {
                                Text(key.name)
                                Text(key.usedAt > 0 ? "Dùng gần nhất \(ago(key.usedAt))" : "Thêm \(ago(key.createdAt)), chưa dùng lần nào").font(.subheadline).foregroundStyle(Color.muted)
                            }
                            Spacer()
                            Button("Gỡ", role: .destructive) { removing = key }.buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44).accessibilityLabel("Gỡ passkey \(key.name)")
                        }
                    }
                    Link("Thêm passkey trên trang web", destination: api.base)
                } header: {
                    TipHeader("Passkey", "passkey")
                }
            }
            Section {
                Button(session.isDemo ? "Thoát nhà mẫu" : "Đăng xuất") { if session.isDemo { Task { await session.signOut() } } else { goingOut = true } }
                if !session.isDemo { Button("Xoá tài khoản của tôi", role: .destructive) { leaving = true }.removes() }
            }
        }
        .navigationTitle("Tài khoản").navigationBarTitleDisplayMode(.inline).tip("account")
        .task { keys = try? await api.get("/api/me/passkeys") } // an older server has none
        .confirmationDialog("Gỡ passkey \(removing?.name ?? "")? Máy đó không đăng nhập bằng passkey này được nữa.", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { key in
            Button("Gỡ passkey", role: .destructive) {
                Task {
                    do { try await api.perform("DELETE", "/api/me/passkeys/\(key.id)") } catch { self.error = error }
                    if let fresh: Passkeys = try? await api.get("/api/me/passkeys") { keys = fresh }
                }
            }
        }
        .confirmationDialog("Đăng xuất khỏi iPhone này? Lần tới bạn phải đăng nhập lại.", isPresented: $goingOut, titleVisibility: .visible) {
            Button("Đăng xuất khỏi iPhone này", role: .destructive) { Task { await session.signOut() } }
        }
        .confirmationDialog("Xoá tài khoản của bạn khỏi máy chủ này? Bạn bị đăng xuất trên mọi thiết bị, và chỉ vào lại được khi quản trị viên thêm bạn.", isPresented: $leaving, titleVisibility: .visible) {
            Button("Xoá tài khoản", role: .destructive) { Task { do { try await session.deleteAccount() } catch { self.error = error } } }
        }
        .errorAlert($error)
    }
}

func ago(_ at: Int) -> String { Date(timeIntervalSince1970: TimeInterval(at)).formatted(.relative(presentation: .named)) }

/// The time alone for today, with the day for any other.
nonisolated func when(_ date: Date) -> String {
    Calendar.current.isDateInToday(date) ? tr("lúc \(date.formatted(date: .omitted, time: .shortened))") : date.formatted(.dateTime.day().month().hour().minute())
}
nonisolated func when(_ at: Int) -> String { when(Date(timeIntervalSince1970: TimeInterval(at))) }

struct UsersView: View {
    let api: API
    @State private var users: [User]?
    @State private var adding = false
    @State private var removing: User?
    @State private var resetting: User?
    @State private var limiting: User?
    @State private var promoting: (user: User, role: Role)?
    @State private var error: Error?

    var body: some View {
        SoftList {
            if users == nil { LoadingOrRetry { await load() } }
            ForEach(users ?? []) { user in
            VStack(alignment: .leading) {
                HStack {
                    VStack(alignment: .leading) {
                        Text(user.name).font(.headline)
                        Text(["google": "Google", "entra": "Microsoft"][user.provider] ?? tr("Mã gửi qua email")).font(.subheadline).foregroundStyle(Color.muted)
                    }
                    Spacer()
                    if !user.protected {
                        Menu {
                            Button("Đặt lại mã đăng nhập", systemImage: "key") { resetting = user }
                            Button("Xoá người dùng", systemImage: "trash", role: .destructive) { removing = user }
                        } label: {
                            Label("Tuỳ chọn cho \(user.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                        }
                    }
                }
                if user.protected {
                    Text("Quản trị viên, đặt trong cấu hình máy chủ").font(.subheadline).foregroundStyle(Color.muted)
                } else {
                    Picker("Vai trò", selection: Binding(get: { user.role }, set: { if $0 != user.role { promoting = (user, $0) } })) {
                        ForEach(Role.allCases) { Text($0.label).tag($0) }
                    }
                    if user.role != .admin {
                        Button { limiting = user } label: {
                            LabeledContent("Được xem") { HStack { Text(sees(user)); Image(systemName: "chevron.right").font(.footnote.weight(.semibold)).accessibilityHidden(true) } }
                                .frame(minHeight: 34).contentShape(.rect)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
        }
        }
        .navigationTitle("Người dùng")
        .tip("roles")
        .toolbar { Button("Thêm người", systemImage: "plus") { adding = true } }
        .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { AddUserView(api: api) }
        .sheet(item: $limiting, onDismiss: { Task { await load() } }) { AccessView(api: api, user: $0) }
        .confirmationDialog("Xoá \(removing?.name ?? "")? Người này bị đăng xuất ngay.", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { user in
            Button("Xoá người dùng", role: .destructive) { run { try await api.perform("DELETE", "/api/users/\(user.id)") } }
        }
        .confirmationDialog("Đổi vai trò của \(promoting?.user.name ?? "") thành \(promoting?.role.label ?? "")?", isPresented: Binding(get: { promoting != nil }, set: { if !$0 { promoting = nil } }), titleVisibility: .visible) {
            if let (user, role) = promoting { Button("Đổi") { run { try await api.perform("PUT", "/api/users/\(user.id)", ["role": role]) } } }
        } message: { Text(promoting?.role.detail ?? "") }
        .confirmationDialog("Đặt lại mã đăng nhập cho \(resetting?.name ?? "")? Lần tới, người này phải quét lại mã QR bằng ứng dụng xác thực. Passkey của họ cũng bị xoá.",
                            isPresented: Binding(get: { resetting != nil }, set: { if !$0 { resetting = nil } }), titleVisibility: .visible, presenting: resetting) { user in
            Button("Đặt lại mã đăng nhập") { run { try await api.perform("POST", "/api/users/\(user.id)/reset-mfa") } }
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func sees(_ user: User) -> String {
        guard let access = user.access, access.limited else { return tr("Mọi camera") }
        let parts = [access.places.isEmpty ? nil : tr("\(access.places.count) khu vực"), access.cameras.isEmpty ? nil : tr("\(access.cameras.count) camera")].compactMap(\.self)
        return parts.isEmpty ? tr("Chưa có camera nào") : parts.joined(separator: ", ")
    }

    private func load() async {
        do { users = try await api.get("/api/users") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}

struct AddUserView: View {
    let api: API
    @Environment(\.dismiss) private var dismiss
    @State private var provider = "google"
    @State private var principal = ""
    @State private var role = Role.viewer
    @State private var asking = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Picker("Đăng nhập bằng", selection: $provider) {
                    Text("Google").tag("google")
                    Text("Microsoft").tag("entra")
                    Text("Mã gửi qua email").tag("email")
                }
                Section {
                    TextField(provider == "entra" ? "Object ID" : "ten@gmail.com", text: $principal)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                        .keyboardType(provider == "entra" ? .asciiCapable : .emailAddress)
                } footer: {
                    if provider == "entra" { Text("Object ID nằm trong trang người dùng của Entra admin center. Người đó cũng thấy mã này khi thử đăng nhập.") }
                }
                Section {
                    Picker("Vai trò", selection: $role) {
                        ForEach(Role.allCases) { Text($0.label).tag($0) }
                    }
                } footer: {
                    Text(role.detail)
                }
            }
            .navigationTitle("Thêm người")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    if busy { ProgressView() } else { Button("Thêm") { if role == .admin { asking = true } else { add() } }.disabled(principal.isEmpty) }
                }
            }
            .cancels(!principal.isEmpty, busy: busy)
            .confirmationDialog("Thêm \(principal) làm quản trị viên?", isPresented: $asking, titleVisibility: .visible) { Button("Thêm người") { add() } } message: { Text(role.detail) }
            .errorAlert($error)
        }
    }

    private func add() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform("POST", "/api/users", ["provider": provider, "principal": principal, "role": role.rawValue])
                dismiss()
            } catch { self.error = error }
        }
    }
}

