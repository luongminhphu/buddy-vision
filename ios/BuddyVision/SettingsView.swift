import SwiftUI

struct SettingsView: View {
    let api: API
    @Environment(Session.self) private var session
    @Environment(AppLock.self) private var lock
    @State private var leaving = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    LabeledContent("Tài khoản", value: session.user?.name ?? "")
                    LabeledContent("Vai trò", value: session.role.label)
                    if !session.isDemo { LabeledContent("Máy chủ", value: api.base.host() ?? "") }
                } footer: {
                    Text(session.role.detail)
                }
                Section {
                    Toggle("Mở khoá bằng \(lock.method)", isOn: Binding(get: { lock.isOn }, set: { on in
                        Task { do { try await lock.set(on) } catch let error as APIError { self.error = error } catch {} } // cancelled: the switch stays
                    }))
                } footer: {
                    Text("Hỏi mỗi khi bạn mở lại ứng dụng trên iPhone này. Bạn vẫn đăng nhập như cũ.")
                }
                if !session.ai.isEmpty {
                    Section {
                        Toggle("Gửi hình tới \(session.ai)", isOn: Binding(get: { session.user?.aiAllowed == true }, set: { on in
                            run { try await api.perform("PUT", "/api/ai-consent", ["allowed": on]); await session.refresh() }
                        }))
                    } footer: {
                        Text("Dùng cho Trợ lý Nhà, Rewind và các lời nhắc cần nhìn hình. Lời nhắc tự chạy khi có ít nhất một quản trị viên đồng ý.")
                    }
                }
                NavigationLink("Giữ nhà") { GuardView(api: api) }
                NavigationLink("Người và đồ vật quen") { KnownView(api: api) }
                NavigationLink("Cá nhân hoá") { ArrangeView(api: api) }
                if session.role == .admin {
                    NavigationLink("Khu vực") { PlacesView(api: api) }
                    NavigationLink("Người dùng") { UsersView(api: api) }
                }
                NavigationLink("Trợ giúp") { HelpView() }
                Button(session.isDemo ? "Thoát nhà mẫu" : "Đăng xuất", role: .destructive) { Task { await session.signOut() } }
                if !session.isDemo { Button("Xoá tài khoản của tôi", role: .destructive) { leaving = true } }
            }
            .navigationTitle("Cài đặt")
            .confirmationDialog("Xoá tài khoản của bạn khỏi máy chủ này? Bạn bị đăng xuất trên mọi thiết bị, và chỉ vào lại được khi quản trị viên thêm bạn.", isPresented: $leaving, titleVisibility: .visible) {
                Button("Xoá tài khoản", role: .destructive) { run { try await session.deleteAccount() } }
            }
            .errorAlert($error)
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task { do { try await work() } catch { self.error = error } }
    }
}

struct UsersView: View {
    let api: API
    @State private var users: [User] = []
    @State private var adding = false
    @State private var removing: User?
    @State private var resetting: User?
    @State private var limiting: User?
    @State private var error: Error?

    var body: some View {
        SoftList { ForEach(users) { user in
            VStack(alignment: .leading) {
                HStack {
                    VStack(alignment: .leading) {
                        Text(user.name).font(.headline)
                        Text(["google": "Google", "entra": "Microsoft"][user.provider] ?? "Mã gửi qua email").font(.subheadline).foregroundStyle(Color.muted)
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
                    Picker("Vai trò", selection: Binding(get: { user.role }, set: { role in
                        run { try await api.perform("PUT", "/api/users/\(user.id)", ["role": role]) }
                    })) {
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
        } }
        .navigationTitle("Người dùng")
        .toolbar { Button("Thêm người", systemImage: "plus") { adding = true } }
        .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { AddUserView(api: api) }
        .sheet(item: $limiting, onDismiss: { Task { await load() } }) { AccessView(api: api, user: $0) }
        .confirmationDialog("Xoá \(removing?.name ?? "")? Người này bị đăng xuất ngay.", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
                            titleVisibility: .visible, presenting: removing) { user in
            Button("Xoá người dùng", role: .destructive) { run { try await api.perform("DELETE", "/api/users/\(user.id)") } }
        }
        .confirmationDialog("Đặt lại mã đăng nhập cho \(resetting?.name ?? "")? Lần tới, người này phải quét lại mã QR bằng ứng dụng xác thực.",
                            isPresented: Binding(get: { resetting != nil }, set: { if !$0 { resetting = nil } }), titleVisibility: .visible, presenting: resetting) { user in
            Button("Đặt lại mã đăng nhập") { run { try await api.perform("POST", "/api/users/\(user.id)/reset-mfa") } }
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func sees(_ user: User) -> String {
        guard let access = user.access, access.limited else { return "Mọi camera" }
        let parts = [access.places.isEmpty ? nil : "\(access.places.count) khu vực", access.cameras.isEmpty ? nil : "\(access.cameras.count) camera"].compactMap(\.self)
        return parts.isEmpty ? "Chưa có camera nào" : parts.joined(separator: ", ")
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
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Thêm") {
                        Task {
                            do {
                                try await api.perform("POST", "/api/users", ["provider": provider, "principal": principal, "role": role.rawValue])
                                dismiss()
                            } catch { self.error = error }
                        }
                    }
                    .disabled(principal.isEmpty)
                }
            }
            .errorAlert($error)
        }
    }
}

struct HelpView: View {
    private let topics: [(String, String)] = [
        ("Camera báo không kết nối được", "Kiểm tra camera có điện và cùng mạng với máy chủ. Vào Camera, mở camera đó, chọn Quản lý camera rồi Sửa kết nối để kiểm tra địa chỉ và mật khẩu. Muốn iPhone báo khi camera mất kết nối, vào Giữ nhà và chọn Bật thông báo."),
        ("Camera không báo sự kiện", "Máy chủ xem được hình nhưng không nhận được tin khi có người. Thường do sai mật khẩu, hoặc tài khoản camera chưa có quyền dùng ONVIF. Mở camera đó, chọn Sửa kết nối. Vài camera không có tính năng này, khi đó bạn vẫn xem trực tiếp được."),
        ("Thêm camera của hãng khác nhau", "Vào Camera, bấm dấu cộng. Buddy Vision tự tìm camera trong mạng. Mở Hướng dẫn theo hãng để biết cần bật gì trên từng camera."),
        ("Sắp xếp ứng dụng theo ý mình", "Vào Cài đặt, Cá nhân hoá. Kéo để đổi thứ tự, tắt mục không dùng, chọn màu và kiểu sáng tối. Cách sắp xếp đi theo tài khoản của bạn, trên cả iPhone và trình duyệt."),
        ("Bản đồ nhà hoạt động thế nào", "Quản trị viên quét nhà bằng iPhone có LiDAR hoặc nhập kích thước phòng, rồi đặt camera vào mô hình. Vùng màu vàng là nơi camera vừa phát hiện chuyển động. Bấm mũi tên ở góc bản đồ để mở lớn và xoay. Bản đồ cho biết khu vực, không phải vị trí chính xác."),
        ("Trợ lý Nhà nhìn thấy gì", "Khi bạn hỏi, máy chủ chụp một ảnh từ camera và gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động."),
        ("Nhắc cửa, đèn và giao hàng", "Trong Giữ nhà, quản trị viên chọn camera nhìn rõ cửa hoặc đèn rồi đặt thời gian. Khi có cảnh báo, cả nhà đều thấy. Ai bấm Để tôi lo thì người khác biết để khỏi lo nữa."),
        ("Xem lại bản ghi", "Mở một camera rồi bấm Xem lại. Bản ghi nằm trên thẻ nhớ của camera hoặc đầu ghi, nên camera cần có thẻ nhớ và đang bật ghi hình. Kéo trên dòng thời gian để tới lúc cần xem, vạch vàng là lúc có sự kiện."),
        ("Chia camera theo khu vực", "Quản trị viên vào Cài đặt, Khu vực để lập cây gồm địa điểm, toà nhà, tầng, phòng. Trong Người dùng, bấm Được xem để cho một người xem vài khu vực hoặc vài camera."),
        ("Đặt tên cho người và xe", "Mở một sự kiện có ảnh rồi bấm Đặt tên. Nếu bật AI gợi ý, lần sau Buddy Vision đoán tên và chờ bạn xác nhận. Người chỉ được so theo quần áo và dáng người, không nhận diện khuôn mặt."),
        ("Mất điện thoại hoặc ứng dụng tạo mã đăng nhập", "Nhờ quản trị viên vào Cài đặt, Người dùng, bấm dấu ba chấm cạnh tên bạn và chọn Đặt lại mã đăng nhập."),
        ("Ba vai trò khác nhau ra sao", "Người xem xem camera, sự kiện và nhận việc khi có cảnh báo. Người vận hành còn quay camera, chỉnh hình ảnh và hỏi Trợ lý Nhà. Quản trị viên quản lý camera, bản đồ, lời nhắc và người dùng."),
    ]

    var body: some View {
        SoftList { ForEach(topics, id: \.0) { topic in
            DisclosureGroup(topic.0) { Text(topic.1).foregroundStyle(Color.muted) }
        } }
        .navigationTitle("Trợ giúp")
    }
}
