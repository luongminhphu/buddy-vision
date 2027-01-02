import SwiftUI

/// Eight pages, the same as on the web. Each holds what belongs together.
struct SettingsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var address: PublicAddress?
    @State private var newVersion = false

    var body: some View {
        NavigationStack {
            SoftForm {
                ForEach(SettingsGroup.all, id: \.symbol) { group in
                    let parts = group.parts(session, domain: address?.domain.isEmpty == false)
                    if let first = parts.first {
                        NavigationLink { SettingsPage(api: api, now: first, address: address) } label: {
                            Label {
                                Text(group.title)
                                Text(newVersion && first == .update ? tr("Có bản mới") : parts.map { String(localized: $0.name) }.joined(separator: ", "))
                            } icon: { Image(systemName: group.symbol) }
                        }
                    }
                }
            }
            .navigationTitle("Cài đặt")
            .toolbar { ThemeButton() }
            .task {
                guard session.role == .admin, !session.isDemo else { return } // the sample home has no domain
                if let update: ServerUpdate = try? await api.get("/api/update") { newVersion = update.isNew }
                address = try? await api.get("/api/address")
            }
        }
    }
}

/// Names whose Vietnamese has another English elsewhere, so they have keys of their own.
extension LocalizedStringResource {
    static let sites = LocalizedStringResource("sites", defaultValue: "Địa điểm") // "Site" is one kind of area
    static let devices = LocalizedStringResource("devices", defaultValue: "Thiết bị") // "Device" is one of them
    static let signIns = LocalizedStringResource("sign-ins", defaultValue: "Đăng nhập") // "Signed in" is what somebody did
}

struct SettingsGroup {
    var title: LocalizedStringResource
    var symbol: String
    var pages: [Guide.Page]

    static let all = [
        SettingsGroup(title: "Cá nhân hoá", symbol: "paintpalette", pages: [.look, .order]),
        SettingsGroup(title: "Tài khoản", symbol: "person.crop.circle", pages: [.account, .users, .signin, .activity]),
        SettingsGroup(title: "Thông báo", symbol: "bell", pages: [.notifications, .reminders, .channels]),
        SettingsGroup(title: "Tự động hoá", symbol: "point.3.connected.trianglepath.dotted", pages: [.automations, .weather, .children]),
        SettingsGroup(title: .sites, symbol: "building.2", pages: [.rules, .rhythm]),
        SettingsGroup(title: .devices, symbol: "web.camera", pages: [.gadgets, .router, .imou, .firmware]),
        SettingsGroup(title: "AI", symbol: "sparkles", pages: [.ai, .aiChip]),
        SettingsGroup(title: "Máy chủ", symbol: "server.rack", pages: [.update, .backup, .domain, .problems, .diagnosis]),
    ]

    /// What this person may see.
    func parts(_ session: Session, domain: Bool) -> [Guide.Page] {
        pages.filter { $0 == .ai ? session.role == .admin || !session.ai.isEmpty : $0 == .domain ? session.role == .admin && domain : $0.opens(for: session.role) }
    }
}

/// One page of the settings. Its parts change places under a row of buttons, so nobody has to go back for the next one.
struct SettingsPage: View {
    let api: API
    @State var now: Guide.Page
    @State var address: PublicAddress?
    @Environment(Session.self) private var session
    @State private var unsaved = false
    @State private var next: Guide.Page? // asked for while something typed is not saved

    var body: some View {
        let group = SettingsGroup.all.first { $0.pages.contains(now) }, parts = group?.parts(session, domain: address?.domain.isEmpty == false) ?? []
        screen
            .environment(\.unsaved, $unsaved)
            .navigationBarTitleDisplayMode(.inline)
            .safeAreaInset(edge: .top, spacing: 0) { if parts.count > 1 { switcher(parts) } }
            .confirmationDialog("Bỏ các thay đổi chưa lưu?", isPresented: Binding(get: { next != nil }, set: { if !$0 { next = nil } }), titleVisibility: .visible, presenting: next) { page in
                Button("Bỏ thay đổi", role: .destructive) { now = page }
            }
            .task {
                if address == nil, group?.pages.contains(.domain) == true, session.role == .admin, !session.isDemo { address = try? await api.get("/api/address") }
            }
    }

    private func switcher(_ parts: [Guide.Page]) -> some View {
        ScrollViewReader { reader in
            ScrollView(.horizontal) {
                HStack(spacing: 8) {
                    ForEach(parts, id: \.self) { page in
                        Button { if unsaved, page != now { next = page } else { now = page } } label: {
                            Text(page.name).font(.subheadline.weight(.medium)).padding(.horizontal, 14).frame(minHeight: 44)
                                .foregroundStyle(page == now ? AnyShapeStyle(Color.onAccent) : AnyShapeStyle(.primary))
                                .background(page == now ? AnyShapeStyle(.tint) : AnyShapeStyle(Color.card), in: .capsule)
                        }
                        .buttonStyle(.plain).accessibilityAddTraits(page == now ? .isSelected : []).id(page)
                    }
                }
                .padding(.horizontal).padding(.vertical, 8)
            }
            .scrollIndicators(.hidden).background(Color.page)
            .onChange(of: now, initial: true) { withAnimation { reader.scrollTo(now, anchor: .center) } }
        }
    }

    @ViewBuilder
    private var screen: some View {
        switch now {
        case .look: LookView()
        case .order: ArrangeView(api: api)
        case .account: AccountView(api: api)
        case .notifications: NotificationsView(api: api)
        case .manage: ManageView(api: api)
        case .rules: HomeRulesView(api: api)
        case .gadgets: GadgetsView(api: api)
        case .homes: HomesView(api: api)
        case .router: RouterView(api: api)
        case .imou: ImouView(api: api)
        case .firmware: FirmwareView(api: api)
        case .reminders: GuardView(api: api)
        case .rhythm: RhythmView(api: api)
        case .channels: ChannelsView(api: api)
        case .ai: AIView(api: api)
        case .aiChip: ChipView(api: api)
        case .diagnosis: DiagnosisView(api: api)
        case .users: UsersView(api: api)
        case .signin: SignInsView(api: api)
        case .activity: ActivityView(api: api)
        case .update: UpdateView(api: api)
        case .backup: BackupView(api: api)
        case .domain: AddressView(api: api, address: $address)
        case .problems: ProblemsView(api: api)
        case .known: KnownView(api: api)
        case .child: ChildrenView(api: api)
        case .children: ChildSettingsView(api: api)
        case .automations: AutomationsView(api: api)
        case .weather: WeatherView(api: api)
        case .counter: CounterView(api: api)
        }
    }
}

extension EnvironmentValues {
    /// Tells the page around a form that something typed there is not saved.
    @Entry var unsaved: Binding<Bool>?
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
        .navigationTitle("Hồ sơ").navigationBarTitleDisplayMode(.inline).tip("account")
        .task { keys = try? await api.get("/api/me/passkeys") } // an older server has none
        .confirmationDialog("Gỡ passkey \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { key in
            Button("Gỡ passkey", role: .destructive) {
                Task {
                    do { try await api.perform("DELETE", "/api/me/passkeys/\(key.id)") } catch { self.error = error }
                    if let fresh: Passkeys = try? await api.get("/api/me/passkeys") { keys = fresh }
                }
            }
        } message: { _ in Text("Máy đó không đăng nhập bằng passkey này được nữa.") }
        .confirmationDialog("Đăng xuất khỏi iPhone này?", isPresented: $goingOut, titleVisibility: .visible) {
            Button("Đăng xuất khỏi iPhone này", role: .destructive) { Task { await session.signOut() } }
        } message: { Text("Lần tới bạn phải đăng nhập lại.") }
        .confirmationDialog("Xoá tài khoản của bạn khỏi máy chủ này?", isPresented: $leaving, titleVisibility: .visible) {
            Button("Xoá tài khoản", role: .destructive) { Task { do { try await session.deleteAccount() } catch { self.error = error } } }
        } message: { Text("Bạn bị đăng xuất trên mọi thiết bị, và chỉ vào lại được khi quản trị viên thêm bạn.") }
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
                            LabeledContent("Được xem") { HStack { Text(sees(user)); Image(systemName: "chevron.right").font(.caption.weight(.semibold)).accessibilityHidden(true) } }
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
        .confirmationDialog("Xoá \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { user in
            Button("Xoá người dùng", role: .destructive) { run { try await api.perform("DELETE", "/api/users/\(user.id)") } }
        } message: { _ in Text("Người này bị đăng xuất ngay.") }
        .confirmationDialog("Đổi vai trò của \(promoting?.user.name ?? "") thành \(promoting?.role.label ?? "")?", isPresented: Binding(get: { promoting != nil }, set: { if !$0 { promoting = nil } }), titleVisibility: .visible) {
            if let (user, role) = promoting { Button("Đổi") { run { try await api.perform("PUT", "/api/users/\(user.id)", ["role": role]) } } }
        } message: { Text(promoting?.role.detail ?? "") }
        .confirmationDialog("Đặt lại mã đăng nhập cho \(resetting?.name ?? "")?",
                            isPresented: Binding(get: { resetting != nil }, set: { if !$0 { resetting = nil } }), titleVisibility: .visible, presenting: resetting) { user in
            Button("Đặt lại mã đăng nhập") { run { try await api.perform("POST", "/api/users/\(user.id)/reset-mfa") } }
        } message: { _ in Text("Lần tới, người này phải quét lại mã QR bằng ứng dụng xác thực. Passkey của họ cũng bị xoá.") }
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

