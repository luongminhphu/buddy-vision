import SwiftUI

/// The home's network equipment: how much each camera sends, and to which countries.
nonisolated struct Router: Codable {
    var address = ""
    var username = "" // empty with an API key
    var checked = 0
    var seen = 0 // how many of the cameras it knows
    var error = ""
}

nonisolated struct Flows: Codable {
    var address = ""
    var port = 2055
    var country = ""
    var last = 0
    var hours = 0 // with reports, in the time asked for
    var sampled = 0 // 1 in so many connections; 0 when the router does not say
    var error = ""
}

nonisolated private struct RouterReply: Decodable { var router: Router? }
nonisolated private struct FlowsReply: Decodable { var flows: Flows?; var collector: String? }

struct RouterView: View {
    let api: API
    @State private var router: RouterReply?
    @State private var flows: FlowsReply?
    @State private var cameras = 0
    @State private var failed: String?
    @State private var form: Form?
    @State private var asking = false
    @State private var error: Error?

    private enum Form: Identifiable { case unifi, flows; var id: Self { self } }

    var body: some View {
        SoftForm {
            if let router, let flows {
                Section {
                    Button { form = .unifi } label: {
                        Label { Text("Kết nối UniFi"); Text(router.router.map { $0.error.isEmpty ? tr("Đã kết nối") : tr("Không đọc được") } ?? tr("Chưa thiết lập")) } icon: { Image(systemName: "network") }
                    }
                    if let on = router.router {
                        LabeledContent("Đọc lần cuối", value: on.checked > 0 ? ago(on.checked) : tr("Chưa đọc"))
                        LabeledContent("Nhận ra camera", value: tr("\(String(on.seen)) trên \(String(cameras))"))
                        if !on.error.isEmpty { Label(on.error, systemImage: "exclamationmark.triangle") }
                        Button { askAgain() } label: { if asking { ProgressView() } else { Text("Kiểm tra lại") } }.disabled(asking)
                    }
                    HelpLink(.unifi)
                } footer: { Text("Dành cho nhà dùng UniFi. UniFi đếm lưu lượng của từng thiết bị trong nhà, nên trang Giám sát biết mỗi camera gửi và nhận bao nhiêu. Máy chủ chỉ đọc, không đổi gì trong UniFi.") }
                Section {
                    Button { form = .flows } label: {
                        Label { Text("Camera gửi tới nước nào"); Text(flows.flows.map { !$0.error.isEmpty ? tr("Không nhận được") : $0.last > 0 ? tr("Đang nhận dữ liệu") : tr("Đang chờ router gửi") } ?? tr("Chưa thiết lập")) } icon: { Image(systemName: "globe") }
                    }
                    if let on = flows.flows {
                        LabeledContent("Nhận lần cuối", value: on.last > 0 ? ago(on.last) : tr("Chưa nhận được gì"))
                        if on.sampled > 1 { LabeledContent("Router báo", value: tr("1 trong \(String(on.sampled)) kết nối")) }
                        if !on.error.isEmpty { Label(on.error, systemImage: "exclamationmark.triangle") }
                        if on.last == 0 { Text("Sau vài phút mà chưa nhận được gì, hãy xem lại địa chỉ nhận và cổng trong router, và xem tường lửa của máy chủ có cho cổng UDP này vào không.").font(.subheadline).foregroundStyle(Color.muted) }
                    }
                    HelpLink(.abroad)
                } footer: { Text("Router báo cho máy chủ mỗi camera kết nối tới địa chỉ IP nào trên Internet, bằng dữ liệu kết nối (NetFlow 9, IPFIX hoặc sFlow). Nước được tra ngay trong máy chủ này, không gửi địa chỉ nào ra ngoài.") }
            }
        }
        .overlay {
            if router == nil || flows == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa tải được dữ liệu", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
                } else { ProgressView() }
            }
        }
        .navigationTitle("Router").navigationBarTitleDisplayMode(.inline)
        .sheet(item: $form) { form in
            NavigationStack {
                switch form {
                case .unifi: UniFiForm(api: api, old: router?.router) { await load() }
                case .flows: FlowsForm(api: api, old: flows?.flows, collector: flows?.collector ?? "") { await load() }
                }
            }
        }
        .refreshable { await load() }
        .task { await load() }
        .errorAlert($error)
    }

    /// Now, instead of at the server's next look.
    private func askAgain() {
        asking = true
        Task {
            defer { asking = false }
            do { try await api.perform("POST", "/api/router/test") } catch { self.error = error }
            await load()
        }
    }

    private func load() async {
        do {
            let all: [Camera] = try await api.get("/api/cameras")
            cameras = all.count
            router = try await api.get("/api/router")
            flows = try await api.get("/api/flows")
            failed = nil
        } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }
}

/// Numbered steps in somebody else's settings.
struct Steps: View {
    var list: [String]

    var body: some View {
        VStack(alignment: .leading, spacing: 6) { ForEach(list.indices, id: \.self) { Text(verbatim: "\($0 + 1). \(list[$0])") } }
    }
}

private struct UniFiForm: View {
    let api: API
    var old: Router?
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var address: String
    @State private var username: String
    @State private var byKey: Bool
    @State private var password = ""
    @State private var key = ""
    @State private var busy = false
    @State private var removing = false
    @State private var error: Error?

    init(api: API, old: Router?, done: @escaping () async -> Void) {
        (self.api, self.old, self.done) = (api, old, done)
        _address = State(initialValue: old?.address ?? "")
        _username = State(initialValue: old?.username ?? "")
        _byKey = State(initialValue: old?.username.isEmpty == true)
    }

    var body: some View {
        SoftForm {
            Section {
                LabeledContent("Địa chỉ UniFi") { TextField(text: $address, prompt: Text(verbatim: "192.168.0.1")) { Text("Địa chỉ UniFi") }.keyboardType(.numbersAndPunctuation).textInputAutocapitalization(.never).autocorrectionDisabled().multilineTextAlignment(.trailing) }
                Picker("Cách đăng nhập", selection: $byKey) {
                    Text("Tài khoản chỉ xem").tag(false)
                    Text("API key").tag(true)
                }
            }
            Section {
                if byKey {
                    SecureField("API key", text: $key)
                } else {
                    TextField("Tên đăng nhập", text: $username).textInputAutocapitalization(.never).autocorrectionDisabled()
                    SecureField("Mật khẩu", text: $password)
                }
                Button { save() } label: { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text("Thử và lưu").frame(maxWidth: .infinity, minHeight: 30) } }
                    .prominent().disabled(busy || address.isEmpty || missing)
            } footer: {
                VStack(alignment: .leading, spacing: 10) {
                    if let old, old.username.isEmpty == byKey { Text("Để trống mật khẩu nếu không đổi.") }
                    Steps(list: byKey ? [tr("Đăng nhập UniFi bằng tài khoản chỉ xem, vì API key có đúng quyền của người tạo."), tr("Mở Settings, Control Plane, Integrations rồi tạo API key.")]
                        : [tr("Trong UniFi, mở Admins & Users và thêm một admin mới."), tr("Chọn Restrict to Local Access Only, rồi đặt tên và mật khẩu."), tr("Ở quyền của Network, chọn View Only.")])
                    Text("Camera cắm vào switch không phải của UniFi thì có thể chỉ đếm được phần đi qua router. Bản này dùng được với UniFi OS như UCG Ultra, Dream Machine và Cloud Key.")
                }
            }
            if old != nil { Button("Gỡ kết nối", role: .destructive) { removing = true }.disabled(busy).removes() }
        }
        .navigationTitle("Kết nối UniFi").navigationBarTitleDisplayMode(.inline)
        .cancels(address != old?.address ?? "" || username != old?.username ?? "" || !(password + key).isEmpty, busy: busy)
        .confirmationDialog("Gỡ kết nối UniFi? Số liệu đã đo vẫn giữ đủ 7 ngày.", isPresented: $removing, titleVisibility: .visible) {
            Button("Gỡ kết nối", role: .destructive) { run { try await api.perform("DELETE", "/api/router") } }
        }
        .errorAlert($error)
    }

    /// The server keeps a secret only for the way of signing in that is already set up.
    private var missing: Bool {
        let kept = old.map { $0.username.isEmpty == byKey } ?? false
        return byKey ? key.isEmpty && !kept : username.isEmpty || password.isEmpty && !kept
    }

    private func save() {
        run { try await api.perform("PUT", "/api/router", ["kind": "unifi", "address": address, "username": byKey ? "" : username, "password": byKey ? "" : password, "key": byKey ? key : ""]) }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work(); await done(); dismiss() } catch { self.error = error }
        }
    }
}

private struct FlowsForm: View {
    let api: API
    var old: Flows?
    var collector: String // where the router must send to, as the server sees itself
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var now: Flows
    @State private var busy = false
    @State private var removing = false
    @State private var error: Error?

    nonisolated private struct Change: Encodable { var address: String, port: Int, country: String }

    init(api: API, old: Flows?, collector: String, done: @escaping () async -> Void) {
        (self.api, self.old, self.collector, self.done) = (api, old, collector, done)
        _now = State(initialValue: old ?? Flows(country: Locale.current.region?.identifier ?? "VN"))
    }

    private static let countries = Locale.Region.isoRegions.map(\.identifier).filter { $0.count == 2 && $0.allSatisfy(\.isLetter) }
        .compactMap { code in Locale.current.localizedString(forRegionCode: code).map { (code, $0) } }.sorted { $0.1.localizedCompare($1.1) == .orderedAscending }

    var body: some View {
        SoftForm {
            Section {
                LabeledContent("IP của router") { TextField(text: $now.address, prompt: Text(verbatim: "192.168.0.1")) { Text("IP của router") }.keyboardType(.numbersAndPunctuation).autocorrectionDisabled().multilineTextAlignment(.trailing) }
                LabeledContent("Cổng nhận") { TextField(value: $now.port, format: .number.grouping(.never)) { Text("Cổng nhận") }.keyboardType(.numberPad).multilineTextAlignment(.trailing) }
                Picker("Nhà bạn ở", selection: $now.country) { ForEach(Self.countries, id: \.0) { Text($0.1).tag($0.0) } }.pickerStyle(.navigationLink)
                Button { save() } label: { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text(old == nil ? "Bật nhận dữ liệu" : "Lưu").frame(maxWidth: .infinity, minHeight: 30) } }
                    .prominent().disabled(busy || now.address.isEmpty || !(1024 ... 65535).contains(now.port))
            } footer: { Text("Để biết nước nào là nước ngoài.") }
            Section {
                ForEach(makers, id: \.0) { name, list in DisclosureGroup(name) { Steps(list: list).font(.subheadline) } }
            } header: { Text("Cài đặt trong router") } footer: { Text("Router cần gửi tới \(there), cổng \(port). Đừng mở cổng này ra Internet.") }
            if old != nil { Button("Tắt nhận dữ liệu", role: .destructive) { removing = true }.disabled(busy).removes() }
            Section {} footer: { Text(verbatim: tr("Dữ liệu tra nước:") + " This site or product includes IP2Location LITE data available from https://lite.ip2location.com.") }
        }
        .navigationTitle("Camera gửi tới nước nào").navigationBarTitleDisplayMode(.inline)
        .cancels(old.map { ($0.address, $0.port, $0.country) != (now.address, now.port, now.country) } ?? !now.address.isEmpty, busy: busy)
        .confirmationDialog("Tắt nhận dữ liệu từ router? Số liệu đã có vẫn giữ đủ 7 ngày.", isPresented: $removing, titleVisibility: .visible) {
            Button("Tắt nhận dữ liệu", role: .destructive) { run { try await api.perform("DELETE", "/api/flows") } }
        }
        .errorAlert($error)
    }

    private var there: String { collector.isEmpty ? tr("IP của máy chủ này") : collector }
    private var port: String { "\(now.port)" }

    /// How each brand's equipment is told to report connections, and which lines cannot. The same as the web's.
    private var makers: [(String, [String])] {
        [("UniFi (UCG, Dream Machine)", [tr("Mở Settings, CyberSecure, Traffic Logging và bật NetFlow (IPFIX)."), tr("Chọn mạng có camera, Version 10, Collector Address \(there), Port \(port)."), tr("Tắt Sampling, hoặc đặt Sampling Rate là 2. Số lớn làm sót kết nối, số nhỏ làm router tốn CPU hơn một chút.")]),
         ("TP-Link Omada", [tr("Router như ER605 và ER7206: chưa thấy tài liệu nào của TP-Link nói gửi được NetFlow hay sFlow, nên không dùng được cho việc này."), tr("Switch dòng SG3000 trở lên có sFlow: mở Maintenance, sFlow, đặt Collector \(there), cổng \(port), rồi bật ở cổng cắm camera.")]),
         ("Aruba", [tr("Switch Aruba CX có sFlow: chạy sflow, rồi sflow collector \(there) port \(port)."), tr("Gateway dùng ArubaOS 8 có IPFIX: mở Configuration, Services, External Services, đặt Collector \(there), cổng \(port)."), tr("Dòng Instant On: chưa thấy tài liệu nào nói gửi được.")]),
         ("Cisco IOS XE", [tr("Tạo flow exporter với destination \(there), transport udp \(port), export-protocol netflow-v9."), tr("Tạo flow record có địa chỉ IPv4 nguồn, IPv4 đích và counter bytes long."), tr("Tạo flow monitor dùng record và exporter đó, đặt cache timeout active 60."), tr("Ở cổng của mạng camera, chạy ip flow monitor cho cả input và output."), tr("Dòng Cisco Business và switch không có Flexible NetFlow thì không dùng được cách này.")]),
         ("Meraki MX, Z", [tr("Mở Network-wide, General, Reporting và bật NetFlow traffic reporting."), tr("Đặt collector \(there), cổng \(port).")])]
    }

    private func save() { run { try await api.perform("PUT", "/api/flows", Change(address: now.address, port: now.port, country: now.country)) } }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work(); await done(); dismiss() } catch { self.error = error }
        }
    }
}
