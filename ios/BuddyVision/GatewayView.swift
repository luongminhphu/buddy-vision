import SwiftUI

// Cổng thiết bị, for admins: smart devices of any make connect to the server or a spoke inside their own network, and
// become sensors and gadgets like all others. The same as server/web/things.js.

/// What a device at the gateway measures, in words.
nonisolated enum Measure {
    static let dangers: Set = ["leak", "smoke", "gas"]

    /// Of those that are either so or not: how it is when so and when not, and how each begins. Nil for a number.
    static func yesNo(_ measures: String?) -> (yes: String, no: String, begins: String, ends: String)? {
        switch measures {
        case "contact": (tr("Đang mở"), tr("Đang đóng"), tr("mở ra"), tr("đóng lại"))
        case "occupancy": (tr("Đang có người"), tr("Không có ai"), tr("thấy có người"), tr("không còn ai"))
        case "leak": (tr("Đang rò nước"), tr("Khô ráo"), tr("báo rò nước"), tr("hết báo rò nước"))
        case "smoke": (tr("Đang có khói"), tr("Không có khói"), tr("báo có khói"), tr("hết báo khói"))
        case "gas": (tr("Đang có khí gas"), tr("Không có khí gas"), tr("báo có khí gas"), tr("hết báo khí gas"))
        case "vibration": (tr("Đang rung"), tr("Đứng yên"), tr("bị rung"), tr("hết rung"))
        case "onOff": (tr("Đang bật"), tr("Đang tắt"), tr("được bật"), tr("được tắt"))
        default: nil
        }
    }

    static func name(_ measures: String?) -> String {
        switch measures {
        case "contact": tr("Cửa")
        case "occupancy": tr("Có người")
        case "leak": tr("Rò nước")
        case "smoke": tr("Khói")
        case "gas": tr("Khí gas")
        case "vibration": tr("Rung")
        case "onOff": tr("Bật tắt")
        case "temperature": tr("Nhiệt độ")
        case "humidity": tr("Độ ẩm")
        case "pressure": tr("Áp suất")
        case "illuminance": tr("Ánh sáng")
        case "co2": "CO₂" as String
        case "pm25": tr("Bụi mịn")
        case "power": tr("Công suất")
        case "energy": tr("Điện đã dùng")
        case "battery": tr("Pin")
        default: tr("Số đo")
        }
    }

    static func symbol(_ measures: String?) -> String {
        ["contact": "door.left.hand.open", "occupancy": "figure.stand", "leak": "drop", "smoke": "smoke", "gas": "carbon.monoxide.cloud", "vibration": "waveform.path", "onOff": "powerplug", "temperature": "thermometer.medium",
         "humidity": "humidity", "pressure": "barometer", "illuminance": "sun.max", "co2": "carbon.dioxide.cloud", "pm25": "aqi.medium", "power": "bolt", "energy": "bolt", "battery": "battery.75percent"][measures ?? ""] ?? "waveform.path.ecg"
    }
}

extension Nodes.Sensor {
    nonisolated var yesNo: Bool { kind == "device" && Measure.yesNo(measures) != nil }
    /// It tells a number, which can have limits.
    nonisolated var counts: Bool { kind != "online" && !yesNo }
    /// An open door is no trouble, a leak is.
    nonisolated var alarming: Bool { state == "silent" || ["low", "high"].contains(state) && (!yesNo || Measure.dangers.contains(measures ?? "")) }
    /// What it is about, in a word or two.
    nonisolated var sort: String { kind == "online" ? tr("Thiết bị còn hoạt động") : kind == "number" ? tr("Số đo") : Measure.name(measures) }
}

extension [Nodes.Sensor] {
    /// What a flow can wait for. Sensors of several sorts share plainer words.
    nonisolated var turns: [(state: String, words: String)] {
        guard let first else { return [] }
        let own: [(state: String, words: String)] = if contains(where: { $0.sort != first.sort }) { [("high", tr("báo có")), ("low", tr("xuống dưới mức thấp")), ("ok", tr("hết báo"))] } else if first.yesNo, let it = Measure.yesNo(first.measures) { [("high", it.begins), ("ok", it.ends)] } else if first.kind == "online" { [("ok", tr("hoạt động lại"))] } else { [("high", tr("vượt mức cao")), ("low", tr("xuống dưới mức thấp")), ("ok", tr("về mức bình thường"))] }
        return own + [("silent", tr("không trả lời"))]
    }
}

/// The gateway of one place, as GET /api/gateways tells.
nonisolated struct Gateway: Codable, Identifiable {
    nonisolated struct Point: Codable, Identifiable {
        var id, measures, unit: String
        var value: Double?
        var `switch`: Bool

        var name: String { self.switch ? tr("Bật tắt") : Measure.name(measures) }
        var now: String { value == nil ? "" : Measure.yesNo(measures).map { value == 0 ? $0.no : $0.yes } ?? Nodes.amount(value, unit) }
        /// Worth choosing from the start: what people buy the device for.
        var usual: Bool { self.switch || Measure.yesNo(measures) != nil && measures != "vibration" || ["temperature", "humidity", "co2", "pm25"].contains(measures) }
    }
    nonisolated struct Thing: Codable, Identifiable {
        var id, name, model: String
        var online: Bool
        var points: [Point]

        var symbol: String { points.contains(where: \.switch) ? "powerplug" : Measure.symbol(points.first { $0.measures != "battery" }?.measures) }
        /// The battery is the least news.
        var words: String {
            if !online { return tr("Không trả lời") }
            let told = points.filter { $0.value != nil }, some = (told.filter { $0.measures != "battery" } + told.filter { $0.measures == "battery" }).prefix(4)
            let list = some.map { Measure.yesNo($0.measures) == nil ? "\($0.name) \($0.now)" : $0.now }.joined(separator: ", ")
            return !list.isEmpty ? list : !model.isEmpty ? model : tr("Chưa gửi số nào")
        }
        /// Its name, with a number when the device has several alike, such as a switch with two buttons.
        func label(_ point: Point) -> String {
            let twins = points.filter { $0.measures == point.measures && $0.switch == point.switch }
            return twins.count > 1 ? "\(point.name) \((twins.firstIndex { $0.id == point.id } ?? 0) + 1)" : point.name
        }
    }
    /// A device in the network that the app can set up by itself.
    nonisolated struct Joinable: Codable, Identifiable {
        var address, name, make, state, server: String // state: free, here, elsewhere, locked or old
        var id: String { address }
        var words: String {
            switch state {
            case "here": tr("Đã nối vào đây")
            case "locked": tr("Có mật khẩu riêng. Hãy nối bằng tay trong app của hãng.")
            case "old": tr("Đời cũ, không nối được kiểu này")
            case "elsewhere": tr("Đang nối tới \(server)")
            default: tr("Chưa nối")
            }
        }
    }
    var node: Int // 0: the server
    var on, online: Bool // online: the place answers
    var user: String
    var port: Int
    var problem: String // why nothing is known of it
    var listening, busy: Bool // busy: another program has the port
    var address: String
    var things: [Thing]

    var id: Int { node }
    var live: Bool { on && online && problem.isEmpty }
    var status: String {
        !online ? tr("Nhà này đang mất kết nối.") : !problem.isEmpty ? problem : !on ? "" : busy ? tr("Một phần mềm khác trên máy này đang dùng cổng \(String(port)). Hãy tắt phần mềm đó, app tự thử lại.") : listening ? "" : tr("Đang mở cổng.")
    }
}

/// What the page knows of the gateways. The page holds it, since a row that scrolls away takes its sheet along.
@Observable final class Gateways {
    struct Adding: Identifiable { var node: Int; var thing: Gateway.Thing; var id: String { "\(node) \(thing.id)" } }
    struct Joining { var node: Int; var device: Gateway.Joinable }
    struct Place: Identifiable { var id: Int }

    var list: [Gateway]?
    var gadgets: [Gadget]?
    var sensors: [Nodes.Sensor] = []
    var homes = Homes()
    var trouble = ""
    var passwords: [Int: String] = [:] // by place, only as long as the page is open: the server never tells them again
    var found: [Int: [Gateway.Joinable]] = [:]
    var joined: Set<String> = []
    var working: Set<String> = []
    var adding: Adding?
    var connecting: Place?
    var closing: Place?
    var moving: Joining?

    func load(_ api: API) async {
        do {
            async let sensors: Nodes = api.get("/api/nodes")
            async let homes: Homes = api.get("/api/homes")
            async let gadgets: [Gadget] = api.get("/api/gadgets")
            let fresh: [Gateway] = try await api.get("/api/gateways")
            (self.sensors, self.homes, self.gadgets) = try await (sensors.sensors, homes, gadgets)
            (list, trouble) = (fresh, "")
        } catch let error as APIError where error.code == "server" { trouble = "" } // an older server has none
        catch where !error.isCancellation { trouble = error.localizedDescription } catch {}
    }

    func name(_ node: Int) -> String { node == 0 ? tr("Nhà có máy chủ") : homes.homes.first { $0.id == node }?.name ?? tr("Nhà khác") }

    func has(_ node: Int, _ thing: Gateway.Thing, _ point: Gateway.Point) -> Bool {
        point.switch ? gadgets?.contains { $0.device == thing.id && $0.option == point.id && $0.node == node } == true
            : sensors.contains { $0.kind == "device" && $0.node == node && $0.address == thing.id && $0.field == point.id }
    }

    /// Turns one on or off. A new password is told this once.
    func put(_ api: API, _ node: Int, on: Bool, renew: Bool = false) async throws {
        if let i = list?.firstIndex(where: { $0.node == node }) { list?[i].on = on }
        do {
            let got: [String: String] = try await api.send("PUT", "/api/nodes/\(node)/gateway", ["on": on, "renew": renew])
            if let new = got["password"], !new.isEmpty { passwords[node] = new }
        } catch { await load(api); throw error }
        await load(api)
    }

    func search(_ api: API, _ node: Int) async throws {
        working.insert("\(node)")
        defer { working.remove("\(node)") }
        found[node] = try await api.get("/api/nodes/\(node)/gateway/found")
    }

    func join(_ api: API, _ one: Joining) async throws {
        let key = "\(one.node) \(one.device.address)"
        working.insert(key)
        defer { working.remove(key) }
        try await api.perform("POST", "/api/nodes/\(one.node)/gateway/join", ["address": one.device.address])
        joined.insert(key)
    }
}

/// One section for each place.
struct GatewaySections: View {
    let api: API
    var gates: Gateways
    @Binding var error: Error?

    var body: some View {
        if let list = gates.list {
            ForEach(list) { gate in
                Section {
                    Toggle(list.count == 1 ? tr("Bật cổng thiết bị") : gates.name(gate.node), isOn: Binding(get: { gate.on }, set: { on in
                        if !on, !gate.things.isEmpty { gates.closing = .init(id: gate.node) } else { run { try await gates.put(api, gate.node, on: on) } }
                    }))
                    .disabled(!gate.on && (!gate.online || !gate.problem.isEmpty))
                    if !gate.status.isEmpty { if gate.on { Label(gate.status, systemImage: "exclamationmark.triangle") } else { Text(gate.status).foregroundStyle(Color.muted) } }
                    if gate.live { inside(gate) }
                } header: { if gate.node == list.first?.node { TipHeader("Cổng thiết bị", "gateway") } } footer: {
                    if gate.node == list.last?.node { Text("Cảm biến và ổ cắm Zigbee, Shelly, Tasmota nối vào đây, ngay trong mạng nhà. Thêm vào app rồi thì dùng được trong Tự động hoá.") }
                }
            }
        } else if !gates.trouble.isEmpty {
            Section("Cổng thiết bị") {
                Label(gates.trouble, systemImage: "exclamationmark.triangle")
                Button("Thử lại") { Task { await gates.load(api) } }
            }
        }
    }

    @ViewBuilder
    private func inside(_ gate: Gateway) -> some View {
        ForEach(gate.things) { thing in row(gate.node, thing) }
        if gate.things.isEmpty { Text("Chưa có thiết bị nào nối vào. Bấm Tìm trong mạng để app tự cài Shelly và Tasmota.").foregroundStyle(Color.muted) }
        let searching = gates.working.contains("\(gate.node)")
        Button { run { try await gates.search(api, gate.node) } } label: { if searching { HStack(spacing: 12) { ProgressView(); Text("Đang tìm trong mạng") } } else { Label("Tìm trong mạng", systemImage: "magnifyingglass") } }.disabled(searching)
        if let found = gates.found[gate.node] {
            ForEach(found) { joinable(gate.node, $0) }
            if found.isEmpty { Text("Không thấy Shelly hay Tasmota nào trong mạng này. Thiết bị Zigbee cần Zigbee2MQTT, bấm Nối thiết bị khác.") }
        }
        Button("Nối thiết bị khác", systemImage: "link") { gates.connecting = .init(id: gate.node) }
    }

    private func row(_ node: Int, _ thing: Gateway.Thing) -> some View {
        let has = thing.points.map { gates.has(node, thing, $0) }
        return HStack {
            Image(systemName: thing.symbol).foregroundStyle(.tint).frame(width: 28).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(thing.name)
                Text(thing.words).font(.subheadline).foregroundStyle(thing.online ? Color.muted : Color.alertText)
            }
            .accessibilityElement(children: .combine)
            Spacer()
            if has.contains(false) {
                let add = { gates.adding = .init(node: node, thing: thing) }
                if has.contains(true) { Button(action: add) { Label("Thêm phần khác của \(thing.name)", systemImage: "plus").labelStyle(.iconOnly).frame(width: 44, height: 44) }.buttonStyle(.borderless) }
                else { Button("Thêm", action: add).buttonStyle(.bordered).frame(minHeight: 44).accessibilityLabel("Thêm \(thing.name)") }
            } else if !has.isEmpty { Label("Đã thêm", systemImage: "checkmark").font(.subheadline).foregroundStyle(Color.muted) }
        }
    }

    private func joinable(_ node: Int, _ one: Gateway.Joinable) -> some View {
        let key = "\(node) \(one.address)", done = gates.joined.contains(key)
        return HStack {
            VStack(alignment: .leading) {
                Text(one.name)
                Text(done ? tr("Đã cài. Thiết bị khởi động lại và hiện trong danh sách sau ít giây.") : "\(one.make), \(one.address). \(one.words)").font(.subheadline).foregroundStyle(Color.muted)
            }
            .accessibilityElement(children: .combine)
            Spacer()
            if gates.working.contains(key) { ProgressView() } else if !done, ["free", "elsewhere"].contains(one.state) {
                Button("Nối") {
                    let next = Gateways.Joining(node: node, device: one)
                    if one.state == "elsewhere" { gates.moving = next } else { run { try await gates.join(api, next) } }
                }
                .buttonStyle(.bordered).frame(minHeight: 44).accessibilityLabel("Nối \(one.name)")
            }
        }
    }

    private func run(_ work: @escaping () async throws -> Void) { Task { do { try await work() } catch where !error.isCancellation { self.error = error } catch {} } }
}

/// Looks again while devices come in, and holds the sheets and questions.
struct KeepsGateways: ViewModifier {
    @Bindable var gates: Gateways
    let api: API
    @Binding var error: Error?

    func body(content: Content) -> some View {
        content
            .task { repeat { await gates.load(api) } while (try? await Task.sleep(for: .seconds(8))) != nil }
            .sheet(item: $gates.adding) { AddThing(api: api, gates: gates, node: $0.node, thing: $0.thing) }
            .sheet(item: $gates.connecting) { ConnectOther(api: api, gates: gates, node: $0.id) }
            .confirmationDialog("Tắt cổng thiết bị?", isPresented: Binding(get: { gates.closing != nil }, set: { if !$0 { gates.closing = nil } }), titleVisibility: .visible, presenting: gates.closing) { place in
                Button("Tắt", role: .destructive) { run { try await gates.put(api, place.id, on: false) } }
            } message: { _ in Text("Cảm biến và đèn nối qua cổng này ngừng cho tới khi bật lại.") }
            .confirmationDialog("Chuyển \(gates.moving?.device.name ?? "") về đây?", isPresented: Binding(get: { gates.moving != nil }, set: { if !$0 { gates.moving = nil } }), titleVisibility: .visible, presenting: gates.moving) { one in
                Button("Chuyển") { run { try await gates.join(api, one) } }
            } message: { one in Text("Thiết bị đang nối tới \(one.device.server). Phần mềm ở đó sẽ không còn thấy thiết bị này.") }
    }

    private func run(_ work: @escaping () async throws -> Void) { Task { do { try await work() } catch { self.error = error } } }
}

/// Which parts of a device to use, and what they are called.
private struct AddThing: View {
    let api: API
    var gates: Gateways
    var node: Int
    var thing: Gateway.Thing
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var chosen: Set<String> = []
    @State private var kinds: [String: String] = [:]
    @State private var ready = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        let left = thing.points.filter { !gates.has(node, thing, $0) }
        NavigationStack {
            SoftForm {
                Section { LabeledContent("Tên gọi") { TextField("Cửa chính", text: $name).multilineTextAlignment(.trailing) } }
                Section("Dùng những gì") {
                    ForEach(left) { point in
                        Toggle(isOn: Binding(get: { chosen.contains(point.id) }, set: { if $0 { chosen.insert(point.id) } else { chosen.remove(point.id) } })) {
                            Label { VStack(alignment: .leading) { Text(thing.label(point)); if !point.now.isEmpty { Text(point.now).font(.subheadline).foregroundStyle(Color.muted) } } } icon: { Image(systemName: Measure.symbol(point.measures)) }
                        }
                        if point.switch, chosen.contains(point.id) {
                            Picker("Đây là", selection: Binding(get: { kinds[point.id] ?? "light" }, set: { kinds[point.id] = $0 })) {
                                Text("Đèn hoặc ổ cắm").tag("light")
                                Text("Còi, tự tắt sau nhiều nhất 5 phút").tag("siren")
                            }
                        }
                    }
                }
                Section { GoButton(title: "Thêm", busy: busy) { save(left.filter { chosen.contains($0.id) }) }.disabled(busy || name.trimmingCharacters(in: .whitespaces).isEmpty || !left.contains { chosen.contains($0.id) }) }
            }
            .navigationTitle("Thêm \(thing.name)").navigationBarTitleDisplayMode(.inline).tip("gateway")
            .cancels(ready && name != thing.name, busy: busy)
            .errorAlert($error)
        }
        .onAppear {
            guard !ready else { return }
            (name, chosen, ready) = (String(thing.name.prefix(40)), Set(left.filter(\.usual).map(\.id)), true)
        }
    }

    private func save(_ points: [Gateway.Point]) {
        let base = name.trimmingCharacters(in: .whitespaces)
        busy = true
        Task {
            defer { busy = false }
            do {
                for point in points {
                    let called = points.count > 1 ? "\(base), \(thing.label(point).lowercased())" : base
                    if point.switch {
                        try await api.perform("POST", "/api/gadgets", Gadget(id: 0, name: called, kind: kinds[point.id] ?? "light", cameraId: "", option: point.id, on: "on", off: "off", isOn: false, offAt: 0, switchedAt: 0, problem: "", node: node, device: thing.id))
                    } else {
                        try await api.perform("POST", "/api/sensors", Nodes.Sensor(node: node, name: called, kind: "device", address: thing.id, field: point.id, measures: point.measures, unit: point.unit))
                    }
                }
                await gates.load(api)
                dismiss()
            } catch {
                await gates.load(api) // those that did get in are no longer offered
                self.error = error
            }
        }
    }
}

/// How to point any other device or Zigbee2MQTT here.
private struct ConnectOther: View {
    let api: API
    var gates: Gateways
    var node: Int
    @Environment(\.dismiss) private var dismiss
    @State private var asking = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        let gate = gates.list?.first { $0.node == node }, password = gates.passwords[node]
        NavigationStack {
            SoftForm {
                if let gate {
                    Section {
                        line(tr("Máy chủ MQTT"), "mqtt://\(gate.address):\(gate.port)")
                        line(tr("Tên đăng nhập"), gate.user)
                        if let password { line(tr("Mật khẩu"), password) }
                    } footer: { Text("Dán các dòng này vào phần MQTT của Zigbee2MQTT hoặc của thiết bị. Chỉ dùng được trong mạng của nhà này.") }
                    Section {
                        Text(password == nil ? "Mật khẩu chỉ hiện lúc tạo. Không còn giữ thì tạo mật khẩu mới." : "Mật khẩu chỉ hiện lần này. Shelly và Tasmota không cần dán, app tự cài.")
                        if password == nil { Button { if gate.things.isEmpty { renew() } else { asking = true } } label: { if busy { ProgressView() } else { Text("Tạo mật khẩu mới") } }.disabled(busy) }
                    }
                }
            }
            .navigationTitle("Nối thiết bị khác").navigationBarTitleDisplayMode(.inline).tip("gateway")
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .confirmationDialog("Tạo mật khẩu mới?", isPresented: $asking, titleVisibility: .visible) {
                Button("Tạo", role: .destructive, action: renew)
            } message: { Text("Mọi thiết bị đang nối sẽ bị ngắt cho tới khi được cài lại với mật khẩu mới.") }
            .errorAlert($error)
        }
    }

    private func line(_ label: String, _ value: String) -> some View {
        HStack {
            VStack(alignment: .leading) {
                Text(label).font(.subheadline).foregroundStyle(Color.muted)
                Text(value).textSelection(.enabled)
            }
            Spacer()
            CopyButton(title: "Sao chép \(label)", text: value).labelStyle(.iconOnly).frame(width: 44, height: 44).buttonStyle(.borderless)
        }
    }

    private func renew() {
        busy = true
        Task {
            defer { busy = false }
            do { try await gates.put(api, node, on: true, renew: true) } catch { self.error = error }
        }
    }
}
