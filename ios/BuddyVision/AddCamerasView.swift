import Network
import SwiftUI

/// Reads the labels of cameras, finds every maker's cameras at once, or takes their addresses, and adds the chosen ones, with one account for each brand.
struct AddCamerasView: View {
    let api: API
    var home: Spoke? // only the cameras there
    @Environment(\.dismiss) private var dismiss
    @State private var homes: [Spoke] = [] // others than the server's own
    @State private var place = 0 // the one whose cameras are wanted
    @State private var way: Way? // nothing is scanned before the person asks
    @State private var turn = 0 // of the search whose answer counts
    @State private var found: [Found]?
    @State private var brands: [Brand] = []
    @State private var chosen: Set<String> = []
    @State private var outcomes: [String: Result<Void, Error>] = [:]
    @State private var logins: [String: Login] = [:] // each brand has its own account
    @State private var address = ""
    @State private var busy = false
    @State private var leaving = false
    @State private var withoutPassword = false
    @State private var error: Error?

    private enum Way { case label, scan, type }

    private struct Place: Encodable { var spoke: Int; var network: String }
    /// The other home that is searched, if any.
    private var there: Spoke? { home ?? homes.first { $0.id == place } }

    private nonisolated struct Wanted: Encodable { var name, url, username, password: String; var new: Bool }

    private struct Login { var username = "admin"; var password = "" }

    private var pending: [Found] { (found ?? []).filter { chosen.contains($0.id) && !$0.added && !isDone($0.id) } }

    private var typed: Bool { pending.contains { logins[$0.account]?.password.isEmpty == false } }

    /// A brand that is about to be tried without a password.
    private var open: String? { pending.map(\.account).unique.first { (logins[$0]?.password ?? "").isEmpty } }

    var body: some View {
        NavigationStack {
            SoftForm {
                switch way {
                case nil: choices
                case .label: LabelSections(api: api)
                case .scan:
                    results
                    typing
                case .type:
                    typing
                    if found?.isEmpty == false { results }
                }
                if way != nil { Section { Button("Cách khác", systemImage: "arrow.uturn.backward") { (way, found, turn) = (nil, nil, turn + 1) }.disabled(busy) } } else {
                    Section { NavigationLink("Thêm camera Xiaomi, IMILAB") { XiaomiView(api: api) } }
                }
                ForEach(pending.map(\.account).unique, id: \.self) { account in
                    let id = String(account.prefix { $0 != "|" }), new = Found.isNew(account), at = homes.first { account.hasSuffix("|\($0.id)") }
                    Section {
                        if new { // never shown again, so it is typed in the open
                            TextField("Mật khẩu mới", text: login(account).password).textInputAutocapitalization(.never).autocorrectionDisabled()
                        } else {
                            TextField("Tên đăng nhập", text: login(account).username).textInputAutocapitalization(.never).autocorrectionDisabled()
                            SecureField("Mật khẩu", text: login(account).password)
                        }
                    } header: {
                        if new { Text(brands.contains { $0.id == id } ? "Mật khẩu mới cho camera \(brandName(id))" : "Mật khẩu mới") } else if let at { Text("Tài khoản \(brandName(id)) ở \(at.name)") } else { Text(brands.contains { $0.id == id } ? "Tài khoản \(brandName(id))" : "Tài khoản camera khác") }
                    } footer: {
                        if new { Text("Từ 8 đến 32 ký tự, có cả chữ và số. Hãy ghi lại, vì app không hiện lại mật khẩu.") } else if let brand = brands.first(where: { $0.id == id }) { Text(brand.account) }
                    }
                }
                if way != nil, way != .label { Section {} footer: {
                    Text("Camera cùng hãng dùng chung một tài khoản. Nếu khác nhau, hãy chọn và thêm từng nhóm. Mỗi camera chỉ được thử một lần để không bị khoá tài khoản.")
                } }
                Section("Hướng dẫn theo hãng") {
                    ForEach(brands) { BrandGuide(brand: $0) }
                }
            }
            .navigationTitle("Thêm camera").tip("add")
            .navigationBarTitleDisplayMode(.inline)
            .safeAreaInset(edge: .bottom) {
                if !pending.isEmpty {
                    Button(action: add) { Text(pending.count > 1 ? "Thêm \(pending.count) camera" : "Thêm camera").frame(maxWidth: .infinity, minHeight: 34) }
                        .prominent().disabled(busy).padding().background(.bar)
                }
            }
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { if typed { leaving = true } else { dismiss() } } } }
            .confirmationDialog("Chưa thêm các camera đang chọn. Bỏ mật khẩu đã nhập?", isPresented: $leaving, titleVisibility: .visible) {
                Button("Đóng, không thêm", role: .destructive) { dismiss() }
            }
            .alert("Thêm camera không có mật khẩu?", isPresented: $withoutPassword) {
                Button("Huỷ", role: .cancel) {}
                Button("Thêm không mật khẩu") { Task { await addAll() } }
            } message: {
                Text("Ô mật khẩu đang trống. Hầu hết camera cần mật khẩu, và có thể khoá tài khoản sau vài lần thử sai.")
            }
            .interactiveDismissDisabled(typed)
            .overlay { if busy { ProgressView() } }
            .task {
                brands = (try? await api.get("/api/brands")) ?? []
                let all: [Spoke]? = try? await api.get("/api/spokes")
                homes = (all ?? []).filter { $0.joinedAt > 0 }
            }
            .errorAlert($error)
        }
    }

    private var choices: some View {
        Section {
            if home == nil, !homes.isEmpty {
                Picker("Camera ở nhà nào", selection: $place) {
                    Text("Nhà có máy chủ").tag(0)
                    ForEach(homes) { Text($0.name).tag($0.id) }
                }
            }
            choice("Quét tem camera", "Nhanh nhất với Imou, Ezviz: app tự tìm camera và đăng nhập.", "qrcode.viewfinder") { way = .label }
            choice("Tự tìm trong mạng", there == nil ? "Máy chủ quét mạng nhà, thường mất dưới 15 giây." : "Thiết bị ở đó quét mạng nhà, thường mất dưới 30 giây.", "dot.radiowaves.left.and.right") { way = .scan; Task { await search() } }
            choice("Tự nhập địa chỉ", "Khi bạn đã biết địa chỉ IP hoặc tên miền của camera.", "keyboard") { (way, found) = (.type, []) }
        }
    }

    private func choice(_ title: LocalizedStringKey, _ detail: LocalizedStringKey, _ symbol: String, action: @escaping () -> Void) -> some View {
        Button(action: action) { Label { VStack(alignment: .leading) { Text(title).foregroundStyle(Color.primary); Text(detail).font(.caption).foregroundStyle(Color.muted) } } icon: { Image(systemName: symbol) } }
    }

    private var typing: some View {
        Section {
            HStack {
                TextField("192.168.1.20", text: $address).keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button("Thêm vào danh sách", action: addAddress).disabled(address.isEmpty || found == nil)
            }
        } header: {
            Text(way == .scan ? "Hoặc nhập địa chỉ" : "Nhập địa chỉ camera")
        } footer: {
            Text("Chỉ cần địa chỉ IP. Máy chủ tự tìm phần còn lại.")
        }
    }

    private var results: some View {
        Section {
            if let found {
                ForEach(found) { row($0) }
                if found.isEmpty { Text("Chưa thấy camera nào. Hãy xem hướng dẫn theo hãng hoặc nhập địa chỉ bên dưới.") }
            } else {
                HStack { ProgressView(); Text(there.map { tr("Đang tìm camera ở \($0.name). Thường mất dưới 30 giây.") } ?? tr("Đang tìm trong mạng nhà bạn")).padding(.leading, 8) }
            }
        } header: {
            HStack {
                Text(way == .scan ? "Camera tìm thấy" : "Camera đã nhập")
                Spacer()
                if way == .scan { Button("Tìm lại") { Task { await search() } }.disabled(found == nil || busy) }
            }
        }
    }

    @ViewBuilder
    private func row(_ item: Found) -> some View {
        let done = item.added || isDone(item.id)
        Button {
            if chosen.remove(item.id) == nil { chosen.insert(item.id) }
        } label: {
            HStack {
                Image(systemName: done ? "checkmark.circle.fill" : chosen.contains(item.id) ? "checkmark.circle" : "circle")
                    .foregroundStyle(.tint)
                VStack(alignment: .leading) {
                    Text(item.title)
                    Text(done ? tr("Đã thêm") : what(item)).font(.caption).foregroundStyle(Color.muted)
                }
            }
        }
        .foregroundStyle(.primary)
        .disabled(done || busy)
        .accessibilityAddTraits(chosen.contains(item.id) ? .isSelected : [])
        if item.new == true, !done {
            Text("Camera này chưa có mật khẩu. Chọn camera rồi đặt mật khẩu bên dưới.").font(.subheadline)
        } else if item.closed == true, !done {
            Text("Camera có đó nhưng chưa cho app khác xem. Bật ONVIF hoặc RTSP trong app của hãng, rồi bấm Tìm lại.").font(.subheadline)
            if let brand = brands.first(where: { $0.id == item.brand }) { BrandGuide(brand: brand) }
        }
        if case .failure(let error)? = outcomes[item.id] {
            Label(error.localizedDescription, systemImage: "exclamationmark.triangle.fill").font(.subheadline).foregroundStyle(.primary)
            if let brand = brands.first(where: { $0.id == item.brand }) { BrandGuide(brand: brand) }
        }
    }

    /// Maker, kind and address, in one line.
    private func what(_ item: Found) -> String {
        let kind = ["ptz": tr("Camera quay quét"), "doorbell": tr("Chuông cửa"), "recorder": tr("Đầu ghi")][item.kind ?? ""]
        return [item.maker?.isEmpty == false ? item.maker : brandName(item.brand), kind, item.host].compactMap(\.self).joined(separator: " · ")
    }

    private func brandName(_ id: String) -> String { brands.first { $0.id == id }?.name ?? tr("Camera khác") }

    private func login(_ brand: String) -> Binding<Login> {
        Binding { logins[brand] ?? Login() } set: { logins[brand] = $0 }
    }

    private func isDone(_ id: String) -> Bool {
        if case .success? = outcomes[id] { true } else { false }
    }

    private func search() async {
        found = nil
        turn += 1
        let mine = turn
        do {
            let list: [Found] = try await api.send("POST", "/api/discover", Place(spoke: there?.id ?? 0, network: there == nil ? PhoneNetwork.current ?? "" : ""))
            guard mine == turn else { return } // too late, the person took another way
            found = list
            chosen = Set(list.filter { !$0.added && $0.closed != true && $0.new != true }.map(\.id))
        } catch where !error.isCancellation {
            guard mine == turn else { return }
            found = []
            self.error = error
        } catch {}
    }

    private func addAddress() {
        guard Self.isAddress(address) else {
            return error = APIError(code: "address", message: tr("Hãy nhập địa chỉ IP như 192.168.1.20, hoặc tên miền của camera."))
        }
        let item = Found(url: Spoke.address(address.trimmingCharacters(in: .whitespaces), in: there?.id ?? 0), name: "Camera \(address)", model: "", brand: "other", added: false)
        if found?.contains(where: { $0.id == item.id }) != true { found = (found ?? []) + [item] }
        chosen.insert(item.id)
        address = ""
    }

    /// An IP address or a name with a dot, alone or as the web or RTSP address of a camera.
    static func isAddress(_ text: String) -> Bool {
        let host = text.trimmingCharacters(in: .whitespaces).replacing(#/^(https?|rtsps?):///#.ignoresCase(), with: "")
            .prefix { !"/?#".contains($0) }.split(separator: "@").last.map(String.init) ?? ""
        let name = host.replacing(#/:\d*$/#, with: "")
        if name.hasPrefix("[") { return IPv6Address(name.trimmingCharacters(in: ["[", "]"])) != nil }
        if name.allSatisfy({ $0.isNumber || $0 == "." }) { return name.split(separator: ".").count == 4 && IPv4Address(name) != nil }
        return name.wholeMatch(of: #/[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+/#) != nil
    }

    private func add() {
        if pending.contains(where: { $0.new == true && (logins[$0.account]?.password ?? "").isEmpty }) { error = APIError(code: "password", message: tr("Hãy nhập mật khẩu mới cho các camera chưa có mật khẩu.")) } else if open == nil { Task { await addAll() } } else { withoutPassword = true }
    }

    private func addAll() async {
        busy = true
        defer { busy = false }
        for item in pending {
            do {
                try await api.perform("POST", "/api/cameras", Wanted(name: item.title, url: item.url, username: login(item.account).wrappedValue.username, password: login(item.account).wrappedValue.password, new: item.new == true))
                outcomes[item.id] = .success(())
            } catch {
                outcomes[item.id] = .failure(error)
                chosen.remove(item.id) // adding again is a deliberate tap, not a repeat
            }
        }
    }
}

private extension [String] {
    var unique: [String] { reduce(into: []) { if !$0.contains($1) { $0.append($1) } } }
}

struct BrandGuide: View {
    var brand: Brand

    var body: some View {
        DisclosureGroup(brand.name) {
            VStack(alignment: .leading, spacing: 8) {
                Text("Nhập: \(brand.account)").font(.subheadline.weight(.semibold))
                ForEach(Array(brand.steps.enumerated()), id: \.offset) { i, step in
                    Text("\(i + 1). \(step)").font(.subheadline)
                }
                Text("Có thêm: \(brand.extras)").font(.subheadline).foregroundStyle(Color.muted)
            }
        }
    }
}

/// The Wi-Fi network this phone is on, so the person never has to type one.
enum PhoneNetwork {
    static var current: String? {
        var list: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&list) == 0, let first = list else { return nil }
        defer { freeifaddrs(list) }
        for item in sequence(first: first, next: { $0.pointee.ifa_next }) {
            guard String(cString: item.pointee.ifa_name) == "en0", let address = item.pointee.ifa_addr, let mask = item.pointee.ifa_netmask,
                  address.pointee.sa_family == UInt8(AF_INET) else { continue }
            func bits(_ p: UnsafeMutablePointer<sockaddr>) -> UInt32 {
                p.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) }
            }
            let ip = bits(address)
            let text = [24, 16, 8, 0].map { String(ip >> $0 & 255) }.joined(separator: ".")
            // Larger networks are scanned only around the phone.
            return "\(text)/\(max(bits(mask).nonzeroBitCount, 22))"
        }
        return nil
    }
}
