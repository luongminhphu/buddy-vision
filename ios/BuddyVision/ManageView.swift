import SwiftUI

// Quản trị, for admins: this server (the hub), the devices in other homes (the spokes), and what they watch there.

/// What GET /api/nodes tells. A figure that is nil was not measured, which is never the same as zero.
nonisolated struct Nodes: Codable {
    nonisolated struct Health: Codable { var cpu, memory, disk, temperature: Double?; var uptime: Int }

    /// What a spoke's program runs on, when it came from a memory card of ours.
    nonisolated struct System: Codable { var built: Int; var version, failure: String }
    /// What it does while the hub can't be reached.
    nonisolated struct Alone: Codable { var cameras, flows: Int }
    /// Whether it finds people by itself while cut off.
    nonisolated struct Finder: Codable {
        var state: String // ready, fetching, unsupported or failed
        var seconds: Double? // for one picture, lately
        var why, error: String? // of failed: refused, fetch, run or slow; and the program's own words

        var words: String {
            switch state {
            case "ready": if let took = seconds, took > 0 { tr("\(took.formatted(.number.precision(.fractionLength(0 ... 1)))) giây mỗi ảnh") } else { tr("Sẵn sàng") }
            case "fetching": tr("Đang chuẩn bị")
            case "unsupported": tr("Máy này không làm được")
            default: tr("Chưa được")
            }
        }
        var reason: String? {
            switch why ?? "" {
            case "refused": tr("Bản nhận ra người tải về không đúng chữ ký hoặc cũ hơn bản đã có.")
            case "fetch": tr("Chưa tải được phần nhận ra người từ Hub.")
            case "run": tr("Phần nhận ra người không chạy được trên máy này.")
            case "slow": tr("Máy này quá chậm để nhận ra người: không trả lời trong một phút.")
            default: nil
            }
        }
    }
    /// An update that waits for a yes.
    struct Update { var node: Node; var system = false }

    nonisolated struct Node: Codable, Identifiable {
        var id: Int // 0 is this server
        var name: String
        var online: Bool
        var host: String
        var networks: [String]?
        var cameras, joinedAt, lastSeen: Int
        var card: Bool
        var state: String // good, trouble, lost, locked, waiting, or unknown before the first measurement
        var reasons: [String]
        var health: Health?
        var delay: Double? // milliseconds
        var traffic: Double? // bits a second
        var checked: Int
        var version: String // empty while unknown, current, waiting, updating or failed
        var failure: String // of the last update, in the program's own words
        var system: System?
        var alone: Alone? // nil while unknown
        var finder: Finder? // nil unless working alone is on and the spoke told; an older server says nothing
        var setup: String // given, waiting or failed
        var setupAt: Int
        var lockedAt: Int? // 0 unless an admin shut its machine out; an older server says nothing

        static let states = ["lost", "trouble", "locked", "waiting", "unknown", "good"]
        var title: String { id == 0 ? "Hub" : name }
        var spoke: Spoke { Spoke(id: id, name: name, online: online, host: host, networks: networks, cameras: cameras, joinedAt: joinedAt, lastSeen: lastSeen, link: "", card: card, lockedAt: lockedAt) }
        var locked: Bool { (lockedAt ?? 0) > 0 }
        var condition: (String, String) {
            switch state {
            case "lost": (tr("Mất kết nối"), "wifi.slash")
            case "trouble": (tr("Cần xem"), "exclamationmark.triangle")
            case "locked": (tr("Đã khoá"), "lock")
            case "waiting": (tr("Chờ cắm thiết bị"), "clock")
            case "good": (tr("Ổn định"), "checkmark.circle")
            default: (tr("Chưa đo"), "ellipsis.circle")
            }
        }
        var words: String { !reasons.isEmpty ? reasons.joined(separator: ", ") : state == "lost" ? tr("Mất kết nối từ \(when(lastSeen))") : condition.0 }
        var versionWords: String { Self.words(version) }
        static func words(_ version: String) -> String {
            switch version {
            case "current": tr("Bản mới nhất")
            case "waiting": tr("Chờ cập nhật")
            case "updating": tr("Đang cập nhật")
            case "failed": tr("Chưa cập nhật được")
            default: tr("Chưa rõ")
            }
        }
        var whyNot: String {
            !online ? tr("Spoke chưa nối lại sau khi cập nhật. Các nhà khác tạm giữ bản cũ.")
                : failure.contains("not signed") ? tr("Bản mới không có chữ ký của Buddy Vision nên Spoke không nhận. Bản cũ vẫn chạy.")
                : failure.contains("cannot reach the hub") ? tr("Bản mới không gọi được về máy chủ từ nơi đó. Bản cũ vẫn chạy.") : tr("Bản mới chưa cài được ở đó. Bản cũ vẫn chạy.")
        }
        var mayUpdate: Bool { online && ["waiting", "failed"].contains(version) }
        var systemBehind: Bool { ["waiting", "updating", "failed"].contains(system?.version) }
        var mayUpdateSystem: Bool { online && version != "updating" && systemBehind && system?.version != "updating" }
        /// A new system is tried once, and the spoke goes back to the old one by itself.
        var whyNoSystem: String {
            let failure = system?.failure ?? ""
            return failure.contains("went back") ? tr("Hệ điều hành mới không chạy tốt ở đó. Spoke đã tự quay lại bản cũ.")
                : failure.contains("not signed") ? tr("Hệ điều hành mới không có chữ ký của Buddy Vision nên Spoke không nhận. Bản cũ vẫn chạy.")
                : failure.contains("no room") ? tr("Thẻ nhớ ở đó không đủ chỗ cho hệ điều hành mới. Bản cũ vẫn chạy.") : tr("Hệ điều hành mới chưa cài được ở đó. Bản cũ vẫn chạy.")
        }
        var setupWords: String {
            switch setup {
            case "given": id == 0 ? tr("Nằm ở đây") : tr("Đã nhận \(when(setupAt))")
            case "failed": tr("Chưa nhận")
            default: tr("Nhận khi nối lại")
            }
        }
    }

    nonisolated struct Sensor: Codable, Identifiable, Equatable {
        var id = 0
        var node = 0
        var name = ""
        var kind = "online" // the device is there; number: one figure that it tells; or device: at the gateway
        var mac = "" // finds the device again at a new address
        var address = ""
        var path = ""
        var field = ""
        var measures: String? // of a device, see Measure
        var unit = ""
        var low, high: Double?
        var state = "" // ok, low, high, silent, or empty before the first reading
        var value: Double?
        var at = 0

        var words: String {
            let yesOrNo = yesNo ? Measure.yesNo(measures) : nil
            let said = switch state {
            case "ok": kind == "online" ? tr("Đang hoạt động") : tr("Bình thường")
            case "low": tr("Thấp hơn mức")
            case "high": tr("Cao hơn mức")
            case "silent": tr("Không trả lời")
            default: tr("Chưa đo")
            }
            let now = if let yesOrNo, ["ok", "high"].contains(state) { state == "ok" ? yesOrNo.no : yesOrNo.yes } else if kind == "online" || state.isEmpty || state == "silent" { said } else { state == "ok" ? Nodes.amount(value, unit) : "\(Nodes.amount(value, unit)), \(said.lowercased())" }
            return old ? tr("\(now), đo \(when(at))") : now
        }
        var old: Bool { at > 0 && Int(Date().timeIntervalSince1970) - at > 900 }
        var mark: Mark { old || state.isEmpty ? .quiet : alarming ? .bad : yesNo && state == "ok" ? .quiet : .good }
    }

    var nodes: [Node]
    var sensors: [Sensor]
    var byItself: Bool

    nonisolated struct Past: Codable {
        nonisolated struct Point: Codable { var at: Int; var cpu, memory, temperature, delay, traffic: Double? }
        nonisolated struct Reading: Codable { var at: Int; var value: Double? }
        var from, until: Int
        var points: [Point]
        var sensors: [String: [Reading]]
    }
    nonisolated struct Device: Codable { var address, mac, maker, camera: String; var modbus: Bool? } // it listens where meters and machines do
    nonisolated struct Number: Codable {
        var path, field: String
        var value: Double
        var measures, unit: String? // where the device's kind is known

        /// What a device calls a number, or what it is when that is known: "voltage2" is the voltage of the second phase.
        var name: String {
            let measures = measures ?? "", phase = measures.last.flatMap { $0.isNumber ? String($0) : nil }
            let what: String? = switch phase == nil ? measures : String(measures.dropLast()) {
            case "power": tr("Công suất")
            case "energy": tr("Điện đã dùng")
            case "energyOut": tr("Điện đã phát")
            case "voltage": tr("Điện áp")
            case "current": tr("Dòng điện")
            case "frequency": tr("Tần số")
            case "temperature": tr("Nhiệt độ")
            case "battery": tr("Pin")
            case "health": tr("Độ bền pin")
            default: nil
            }
            if let what { return phase.map { tr("\(what) pha \($0)") } ?? what }
            guard path.hasPrefix("modbus:") else { return field }
            return switch form {
            case "u16": tr("16 bit")
            case "i16": tr("16 bit có dấu")
            case "u32": tr("32 bit")
            case "i32": tr("32 bit có dấu")
            case "f32": tr("32 bit số lẻ")
            case "u32s": tr("32 bit đảo")
            case "i32s": tr("32 bit có dấu đảo")
            case "f32s": tr("32 bit số lẻ đảo")
            case "u64": tr("64 bit")
            case "bit": tr("Bật tắt")
            default: field
            }
        }
        /// How a register of a machine is read.
        var form: String { let parts = field.split(separator: "/", omittingEmptySubsequences: false); return parts.count > 2 ? String(parts[2]) : "" }
        /// Many machines send 2301 to say 230.1.
        func divided(by divide: Int) -> Number {
            guard let factor = [10: "0.1", 100: "0.01", 1000: "0.001"][divide] else { return self }
            return Number(path: path, field: "\(field)/\(factor)", value: value / Double(divide), measures: measures, unit: unit)
        }
    }

    static func amount(_ value: Double?, _ unit: String) -> String {
        guard let value else { return tr("Chưa rõ") }
        return value.formatted(.number.precision(.fractionLength(0 ... 1))) + (unit.isEmpty || unit == "%" ? unit : " \(unit)")
    }
    static func percent(_ value: Double?) -> String { amount(value?.rounded(), "%") }
    static func degrees(_ value: Double?) -> String { amount(value?.rounded(), "°C") }
    static func long(_ seconds: Int) -> String { seconds >= 172_800 ? tr("\(String(seconds / 86400)) ngày") : seconds >= 7200 ? tr("\(String(seconds / 3600)) giờ") : tr("\(String(max(1, seconds / 60))) phút") }

    /// The unit that a device most likely means, from what it calls the number.
    static func unit(of field: String) -> String {
        [(#"(tC|temperature|temp)$"#, "°C"), (#"(rh|humidity|percent)$"#, "%"), (#"(apower|power)$"#, "W"), (#"voltage$"#, "V"), (#"current$"#, "A"), (#"pressure$"#, "hPa")]
            .first { field.range(of: $0.0, options: [.regularExpression, .caseInsensitive]) != nil }?.1 ?? ""
    }
}

struct ManageView: View {
    let api: API
    @State private var data: Nodes?
    @State private var opened: Int?
    @State private var chosen: Int? // its figures are open on the map
    @State private var only = "" // the state that is lit up there
    @State private var monitor: Monitor?
    @State private var unmeasured: String? // why there is no news of the cameras
    @State private var lens: String? // the camera whose figures are open
    @State private var health: String? // the camera whose page is open
    @State private var watching: Camera?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var second = SecondHub()
    @State private var adding = false
    @State private var name = ""
    @State private var installing: Spoke?
    @State private var updating: Nodes.Update?
    @State private var work = SensorWork()
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let data {
                let spokes = data.nodes.filter { $0.id != 0 }
                Section { tally(data.nodes) }.listRowInsets(EdgeInsets()).listRowBackground(Color.clear)
                Section {
                    VStack(alignment: .leading, spacing: 0) {
                        StarMap(nodes: data.nodes, sensors: data.sensors, monitor: monitor, chosen: Binding(get: { chosen }, set: choose), only: only, add: add)
                        if let node = data.nodes.first(where: { $0.id == chosen }) {
                            Divider()
                            about(node, data.sensors.filter { $0.node == node.id }).padding(16)
                        }
                    }
                }
                .listRowInsets(EdgeInsets())
                if spokes.isEmpty { Section { Text("Chưa có Spoke nào. Cắm một Raspberry Pi 4 ở nhà, văn phòng hoặc nhà xưởng khác, nó tự nối về đây.") } }
                cameras(data.nodes)
                SecondHubSection(api: api, second: second)
                SensorSection(data: data, node: nil, work: $work)
                updates(data, spokes)
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Quản trị").navigationBarTitleDisplayMode(.inline)
        .toolbar { ToolbarItem(placement: .topBarTrailing) { Button("Thêm nhà", systemImage: "plus", action: add) } }
        .tip("manage")
        .refreshable { await load(); await measure() }
        .navigationDestination(item: $opened) { NodeView(api: api, id: $0, data: $data) }
        .navigationDestination(item: $health) { MonitoredCamera(api: api, id: $0, data: monitor) }
        .navigationDestination(item: $watching) { CameraView(api: api, camera: $0) }
        .alert("Thêm nhà", isPresented: $adding) {
            TextField("Nhà ba mẹ", text: $name)
            Button("Huỷ", role: .cancel) {}
            Button("Tiếp tục") { Task { do { installing = try await api.send("POST", "/api/spokes", ["name": name]) } catch { self.error = error } } }.disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
        } message: { Text("Cắm một Raspberry Pi 4 ở nhà đó. Nó tự tìm camera và nối về đây. Không phải chỉnh router.") }
        .sheet(item: $installing, onDismiss: { Task { await load() } }) { InstallView(api: api, home: $0) }
        .updatesSpoke($updating, api: api, error: $error) { await load() }
        .worksOnSensors($work, api: api, data: data, error: $error) { await load() }
        .task {
            repeat { await load(quiet: data != nil) } while (try? await Task.sleep(for: .seconds(15))) != nil
        }
        .modifier(KeepsSecondHub(second: second, api: api, on: true, error: $error))
        .task { repeat { await measure() } while (try? await Task.sleep(for: .seconds(30))) != nil } // the map doesn't wait for the cameras
        .errorAlert($error)
    }

    private func add() { name = ""; adding = true }

    private func choose(_ id: Int?) { withAnimation(reduceMotion ? nil : .spring(duration: 0.5, bounce: 0.25)) { (chosen, only) = (id, "") } }

    /// How many are in each state; pressing one lights them up on the map.
    private func tally(_ nodes: [Nodes.Node]) -> some View {
        ScrollView(.horizontal) { HStack(spacing: 12) {
            ForEach(Nodes.Node.states.reversed(), id: \.self) { state in
                let some = nodes.filter { $0.state == state }
                if let (words, symbol) = some.first?.condition {
                    Button { withAnimation(reduceMotion ? nil : .default) { (only, chosen) = (only == state ? "" : state, nil) } } label: {
                        HStack(spacing: 6) {
                            Image(systemName: symbol)
                            Text(words).lineLimit(1)
                            Text(some.count.formatted()).fontWeight(.semibold)
                        }
                        .foregroundStyle(Monitor.Row.colour(state)).padding(.horizontal, 12).frame(minWidth: 44, minHeight: 44)
                        .background { if only == state { Capsule().fill(Color.card).strokeBorder(Monitor.Row.colour(state)) } }
                        .contentShape(.capsule)
                    }
                    .buttonStyle(.plain).accessibilityLabel("\(words): \(some.count.formatted())").accessibilityAddTraits(only == state ? .isSelected : [])
                }
            }
        } }
        .scrollIndicators(.hidden)
        .accessibilityElement(children: .contain).accessibilityLabel("Lọc theo tình trạng")
    }

    /// The card under the map: how it is, what to do about it, and the way to all the rest.
    @ViewBuilder
    private func about(_ node: Nodes.Node, _ sensors: [Nodes.Sensor]) -> some View {
        let hint = node.state == "lost" ? tr("Kiểm tra điện và dây mạng ở đó. Có mạng là nó tự nối lại.") : node.state == "locked" ? tr("Thiết bị ở đó không nối vào được, camera ở đó ngừng.") : node.state == "waiting" ? tr("Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.")
            : node.version == "failed" ? node.whyNot : node.system?.version == "failed" ? node.whyNoSystem : node.online && node.health == nil && node.checked > 0 ? tr("Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.") : ""
        VStack(alignment: .leading, spacing: 12) {
            CardHead(title: node.title, words: node.words, symbol: node.condition.1, state: node.state) { choose(nil) }
            if !hint.isEmpty { Text(hint) }
            let wrong = node.online ? monitor?.wrong(at: node.id) ?? [] : []
            ForEach(wrong.prefix(3)) { row in
                Button { health = row.id } label: {
                    VStack(alignment: .leading, spacing: 2) { Text(row.name).foregroundStyle(.tint); Lamp(mark: .bad, text: row.words).font(.subheadline) }.frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).contentShape(.rect)
                }
                .buttonStyle(.plain)
            }
            if wrong.count > 3 { Text("Và \(String(wrong.count - 3)) camera khác").font(.subheadline).foregroundStyle(Color.muted) }
            ForEach(sensors) { one in
                VStack(alignment: .leading, spacing: 2) { Text(one.name); Lamp(mark: one.mark, text: one.words).font(.subheadline) }.accessibilityElement(children: .combine)
            }
            if node.state == "waiting" { GoButton(title: "Cài thiết bị", busy: false) { link(node) } } else {
                if node.mayUpdate { WideButton(title: node.version == "failed" ? "Thử lại" : "Cập nhật ngay") { updating = .init(node: node) } }
                else if node.mayUpdateSystem { WideButton(title: node.system?.version == "failed" ? "Thử lại hệ điều hành" : "Cập nhật hệ điều hành") { updating = .init(node: node, system: true) } }
                WideButton(title: "Xem chi tiết") { opened = node.id }
            }
        }
    }

    private func link(_ node: Nodes.Node) { Task { do { installing = try await api.send("POST", "/api/spokes/\(node.id)/link", [String: String]()) } catch { self.error = error } } }

    @ViewBuilder
    private func cameras(_ places: [Nodes.Node]) -> some View {
        if let monitor, !monitor.cameras.isEmpty {
            Section {
                CameraHealth(monitor: monitor, places: places, chosen: Binding(get: { lens }, set: { id in withAnimation(reduceMotion ? nil : .default) { lens = id } }), watch: watch) { health = $0 }.listRowInsets(EdgeInsets())
                ForEach([monitor.router?.error, monitor.flows?.error].compactMap(\.self).filter { !$0.isEmpty }, id: \.self) { problem in
                    Label(problem, systemImage: "exclamationmark.triangle")
                    NavigationLink("Mở cài đặt router") { RouterView(api: api) }
                }
            } header: { TipHeader("Sức khoẻ camera", "monitor") }
        } else if monitor == nil, let unmeasured { Section("Sức khoẻ camera") { Label(unmeasured, systemImage: "exclamationmark.triangle") } }
    }

    private func watch(_ id: String) { Task { do { let all: [Camera] = try await api.get("/api/cameras"); watching = all.first { $0.id == id } } catch { self.error = error } } }

    private func measure() async {
        do { (monitor, unmeasured) = (try await api.get("/api/monitor?days=1"), nil) } catch where !error.isCancellation { unmeasured = error.localizedDescription } catch {}
    }

    private func updates(_ data: Nodes, _ spokes: [Nodes.Node]) -> some View {
        let joined = spokes.filter { $0.joinedAt > 0 && !$0.locked }, behind = joined.filter { $0.version != "current" || $0.systemBehind }
        return Section {
            Toggle("Tự cập nhật", isOn: Binding(get: { data.byItself }, set: { on in
                self.data?.byItself = on
                Task {
                    do { try await api.perform("PUT", "/api/nodes/updates", ["byItself": on]) } catch { self.error = error }
                    await load()
                }
            }))
            if !joined.isEmpty { // the map shows which ones
                if behind.isEmpty { Label("Mọi Spoke đang chạy bản mới nhất.", systemImage: "checkmark") }
                else { Label("\(behind.count) nơi chờ bản mới. Một nhà cập nhật trước, chạy ổn thì các nhà khác mới theo.", systemImage: "arrow.down") }
            }
        } header: { Text("Cập nhật Spoke") }
    }

    private func load(quiet: Bool = false) async {
        do { data = try await api.get("/api/nodes") } catch where !error.isCancellation { if !quiet { self.error = error } } catch {}
    }
}

// MARK: - One place

private struct NodeView: View {
    let api: API
    var id: Int
    @Binding var data: Nodes?
    @Environment(\.dismiss) private var dismiss
    @Environment(Session.self) private var session
    @State private var past: Nodes.Past?
    @State private var days = 1
    @State private var name = ""
    @State private var second = SecondHub()
    @State private var renaming = false
    @State private var removing = false
    @State private var replacing = false
    @State private var locking = false
    @State private var installing: Spoke?
    @State private var filling: Spoke? // gets cameras
    @State private var updating: Nodes.Update?
    @State private var work = SensorWork()
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        if let data, let node = data.nodes.first(where: { $0.id == id }) {
            SoftForm {
                about(node)
                if id == 0 { SecondHubSection(api: api, second: second) }
                if node.state != "waiting" {
                    SensorSection(data: data, node: id, work: $work)
                    if let past { charts(past, data.sensors.filter { $0.node == id && $0.counts }) }
                }
            }
            .navigationTitle(node.title).navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if id > 0, node.joinedAt > 0 { ToolbarItem(placement: .topBarTrailing) { Tip("lock") } }
                if id > 0 { ToolbarItem(placement: .topBarTrailing) { menu(node) } }
            }
            .refreshable { await load() }
            .task(id: days) {
                repeat { await load() } while (try? await Task.sleep(for: .seconds(15))) != nil
            }
            .alert("Đổi tên", isPresented: $renaming) {
                TextField("Tên nhà", text: $name)
                Button("Huỷ", role: .cancel) {}
                Button("Lưu") { run { try await api.perform("PUT", "/api/spokes/\(id)", ["name": name]) } }.disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            .confirmationDialog("Gỡ \(node.name)?", isPresented: $removing, titleVisibility: .visible) {
                Button("Gỡ", role: .destructive) { run { try await api.perform("DELETE", "/api/spokes/\(id)"); dismiss() } }
            } message: { Text(node.cameras > 0 ? "\(node.cameras) camera ở đó cũng bị xoá khỏi Buddy Vision, cùng sự kiện đã lưu. Muốn có lại thì phải cài từ đầu." : "Thiết bị ở đó không nối được nữa. Muốn có lại thì phải cài từ đầu.") }
            .confirmationDialog("Tạo thẻ nhớ cho thiết bị mới?", isPresented: $replacing, titleVisibility: .visible) {
                Button("Tiếp tục") { link() }
            } message: { Text(node.locked ? "Thiết bị đã khoá không nối lại được nữa. Camera giữ nguyên." : "Thiết bị đang dùng vẫn chạy cho tới khi thiết bị mới được cắm. Camera giữ nguyên.") }
            .modifier(LocksSpoke(name: node.name, locked: node.locked, asking: $locking) { method in run { try await api.perform(method, "/api/spokes/\(id)/lock") } })
            .sheet(item: $installing, onDismiss: { Task { await load() } }) { InstallView(api: api, home: $0) }
            .sheet(item: $filling, onDismiss: { Task { await load() } }) { AddCamerasView(api: api, home: $0) }
            .updatesSpoke($updating, api: api, error: $error) { await load() }
            .worksOnSensors($work, api: api, data: data, error: $error) { await load() }
            .modifier(KeepsSecondHub(second: second, api: api, on: id == 0, error: $error))
            .errorAlert($error)
        } else {
            ContentUnavailableView("Không tìm thấy nơi này", systemImage: "wifi.router", description: Text("Có thể nó đã bị gỡ."))
        }
    }

    private func menu(_ node: Nodes.Node) -> some View {
        Menu {
            Button("Đổi tên", systemImage: "pencil") { name = node.name; renaming = true }
            if node.joinedAt > 0 { Button("Thay thiết bị", systemImage: "arrow.clockwise") { replacing = true } }
            if node.locked { Button("Mở khoá Spoke", systemImage: "lock.open") { locking = true } } else if node.joinedAt > 0 { Button("Khoá Spoke", systemImage: "lock") { locking = true } }
            Button("Gỡ", systemImage: "trash", role: .destructive) { removing = true }
        } label: { Label("Tuỳ chọn cho \(node.name)", systemImage: "ellipsis") }
    }

    @ViewBuilder
    private func about(_ node: Nodes.Node) -> some View {
        let x = node.health
        Section {
            Label { Text(node.reasons.isEmpty ? node.condition.0 : node.reasons.joined(separator: ", ")) } icon: { Image(systemName: node.condition.1).foregroundStyle(Monitor.Row.colour(node.state)) }.font(.headline)
            if node.state == "lost" { Text("Lần cuối thấy \(when(node.lastSeen)). Kiểm tra thiết bị ở đó còn điện và còn dây mạng không. Khi có mạng lại, nó tự nối trong vòng một phút.") }
            if node.state == "locked" {
                Text("Khoá từ \(when(node.lockedAt ?? 0)).")
                Text("Thiết bị ở đó không nối vào được, camera ở đó ngừng.")
                Text("Mất hẳn thiết bị thì bấm Thay thiết bị, rồi đổi mật khẩu các camera ở đó.")
                Button("Mở khoá Spoke") { locking = true }
            }
            if node.version == "failed" { failure(node.whyNot) }
            if node.system?.version == "failed" { failure(node.whyNoSystem) }
            if node.state == "waiting" {
                Text("Chưa có thiết bị nào nối về. Bấm Cài thiết bị để tải thẻ nhớ cho Raspberry Pi.")
                GoButton(title: "Cài thiết bị", busy: false) { link() }
            } else {
                if node.online {
                    if id > 0 { LabeledContent("Trả lời", value: Monitor.delay(node.delay)) }
                    LabeledContent("Bộ xử lý", value: Nodes.percent(x?.cpu))
                    LabeledContent("Bộ nhớ", value: Nodes.percent(x?.memory))
                    LabeledContent("Ổ đĩa", value: Nodes.percent(x?.disk))
                    LabeledContent("Nhiệt độ", value: Nodes.degrees(x?.temperature))
                    if x == nil, node.checked > 0 { Text("Spoke ở đây chạy bản cũ nên chưa báo sức khoẻ. Nó báo được sau khi cập nhật.").foregroundStyle(Color.muted) }
                }
                if id > 0, let alone = node.alone {
                    if alone.cameras > 0 { LabeledContent("Khi mất mạng", value: tr("Tự nghe \(String(alone.cameras)) camera, chạy \(String(alone.flows)) luồng")) }
                    else { NavigationLink { HomeRulesView(api: api) } label: { LabeledContent("Khi mất mạng", value: tr("Chưa tự làm gì")) } }
                }
                if id > 0, let finder = node.finder { LabeledContent("Tự nhận ra người", value: finder.words) }
                DisclosureGroup("Số liệu chi tiết") {
                    VStack(spacing: 12) {
                        if let x, x.uptime > 0 { LabeledContent("Máy bật được", value: Nodes.long(x.uptime)) }
                        if id > 0, node.online { LabeledContent("Gửi về Hub", value: Monitor.speed(node.traffic)) }
                        LabeledContent("Camera", value: node.cameras.formatted())
                        if !node.host.isEmpty { LabeledContent("Máy", value: node.host) }
                        if let networks = node.networks, !networks.isEmpty { LabeledContent("Mạng ở đó", value: networks.joined(separator: ", ")) }
                        if id > 0 { LabeledContent("Phiên bản", value: node.versionWords) }
                        if let system = node.system { LabeledContent("Hệ điều hành", value: "\(Nodes.Node.words(system.version)), \(Date(timeIntervalSince1970: TimeInterval(system.built)).formatted(date: .numeric, time: .omitted))") }
                        LabeledContent("Dữ liệu từ Hub", value: node.setupWords)
                    }
                }
                if id > 0, let finder = node.finder, finder.state == "failed" {
                    if let why = finder.reason { failure(why) }
                    Button("Thử lại") { run { try await api.perform("POST", "/api/nodes/\(id)/finder") } }.disabled(busy)
                }
                if node.setup == "failed" { Button("Gửi lại dữ liệu từ Hub") { run { try await api.perform("POST", "/api/nodes/\(id)/setup") } }.disabled(busy) }
                if node.mayUpdate { Button(node.version == "failed" ? "Thử cập nhật lại" : "Cập nhật ngay") { updating = .init(node: node) } }
                if node.mayUpdateSystem { Button(node.system?.version == "failed" ? "Thử lại hệ điều hành" : "Cập nhật hệ điều hành") { updating = .init(node: node, system: true) } }
                if id == 0 { NavigationLink("Cập nhật máy chủ") { SettingsPage(api: api, now: .update) } } else if node.online { GoButton(title: "Thêm camera ở đây", busy: false) { filling = node.spoke } }
            }
        }
    }

    private func failure(_ why: String) -> some View { Label { Text(why) } icon: { Image(systemName: "exclamationmark.triangle").foregroundStyle(Color.alert) } }

    @ViewBuilder
    private func charts(_ past: Nodes.Past, _ sensors: [Nodes.Sensor]) -> some View {
        let points = past.points
        Section("Theo thời gian") {
            Picker("Khoảng thời gian", selection: $days) {
                Text("24 giờ qua").tag(1)
                Text("7 ngày qua").tag(7)
            }
            .pickerStyle(.segmented)
        }
        trend("Bộ xử lý và bộ nhớ", past, [(tr("Bộ xử lý"), points.map { ($0.at, $0.cpu) }), (tr("Bộ nhớ"), points.map { ($0.at, $0.memory) })], Nodes.percent)
        trend("Thời gian trả lời", past, [(tr("Trả lời"), points.map { ($0.at, $0.delay) })], Monitor.delay)
        trend("Nhiệt độ máy", past, [(tr("Nhiệt độ"), points.map { ($0.at, $0.temperature) })], Nodes.degrees)
        trend("Gửi về Hub", past, [(tr("Gửi"), points.map { ($0.at, $0.traffic) })], Monitor.speed)
        ForEach(sensors) { one in Trend(title: Text(one.name), from: past.from, until: past.until, series: [(one.name, (past.sensors["\(one.id)"] ?? []).map { ($0.at, $0.value) })]) { Nodes.amount($0, one.unit) } }
    }

    private func trend(_ title: LocalizedStringKey, _ past: Nodes.Past, _ series: [(String, [(Int, Double?)])], _ unit: @escaping (Double?) -> String) -> Trend { Trend(title: Text(title), from: past.from, until: past.until, series: series, unit: unit) }

    /// Makes the link that joins the home, and shows what to do with it.
    private func link() { Task { do { installing = try await api.send("POST", "/api/spokes/\(id)/link", [String: String]()) } catch { self.error = error } } }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch { self.error = error }
            await load()
        }
    }

    /// What is shown stays when an answer fails; the next one comes in seconds.
    private func load() async {
        let asked = days
        if let now: Nodes = try? await api.get("/api/nodes") { data = now }
        if let now: Nodes.Past = try? await api.get("/api/nodes/\(id)/history?days=\(asked)"), asked == days { past = now }
    }
}

/// Asks before a machine is shut out, and before it is let in again.
private struct LocksSpoke: ViewModifier {
    let name: String
    let locked: Bool
    @Binding var asking: Bool
    let perform: (String) -> Void

    func body(content: Content) -> some View {
        content
            .confirmationDialog("Khoá Spoke ở \(name)?", isPresented: Binding(get: { asking && !locked }, set: { asking = $0 }), titleVisibility: .visible) {
                Button("Khoá Spoke", role: .destructive) { perform("POST") }
            } message: { Text("Thiết bị ở đó bị ngắt ngay và không nối lại được, camera ở đó ngừng. Camera, sự kiện và cài đặt vẫn giữ. Bạn mở khoá lại được bất cứ lúc nào.") }
            .confirmationDialog("Mở khoá Spoke ở \(name)?", isPresented: Binding(get: { asking && locked }, set: { asking = $0 }), titleVisibility: .visible) {
                Button("Mở khoá Spoke") { perform("DELETE") }
            } message: { Text("Chỉ mở khoá khi thiết bị đang ở trong tay bạn. Nó tự nối lại trong khoảng 10 phút.") }
    }
}

private struct UpdatesSpoke: ViewModifier {
    @Binding var update: Nodes.Update?
    let api: API
    @Binding var error: Error?
    var done: () async -> Void

    func body(content: Content) -> some View {
        content.confirmationDialog(update?.system == true ? "Cập nhật hệ điều hành ở \(update?.node.name ?? "")?" : "Cập nhật Spoke ở \(update?.node.name ?? "")?", isPresented: Binding(get: { update != nil }, set: { if !$0 { update = nil } }), titleVisibility: .visible, presenting: update) { one in
            Button("Cập nhật") {
                Task {
                    do { try await api.perform("POST", "/api/nodes/\(one.node.id)/\(one.system ? "system" : "update")") } catch { self.error = error }
                    await done()
                }
            }
        } message: { one in Text(one.system ? "Spoke khởi động lại để thử bản mới, camera ở đó ngắt vài phút. Nếu bản mới không nối về đây trong 10 phút, Spoke tự quay lại bản cũ." : "Camera ở đó ngắt trong khoảng một phút. Nếu bản mới không gọi được về đây, Spoke giữ bản cũ.") }
    }
}

private extension View {
    func updatesSpoke(_ update: Binding<Nodes.Update?>, api: API, error: Binding<Error?>, done: @escaping () async -> Void) -> some View { modifier(UpdatesSpoke(update: update, api: api, error: error, done: done)) }
    func worksOnSensors(_ work: Binding<SensorWork>, api: API, data: Nodes?, error: Binding<Error?>, done: @escaping () async -> Void) -> some View { modifier(WorksOnSensors(work: work, api: api, data: data, error: error, done: done)) }
}

// MARK: - Sensors

/// What is being done to a sensor. The page holds it, since a row that scrolls away takes its sheet along.
private struct SensorWork {
    struct Form: Identifiable { var id: Int { sensor.id }; var sensor: Nodes.Sensor }
    var form: Form? // a sensor numbered 0 is a new one
    var removing: Nodes.Sensor?
}

private struct WorksOnSensors: ViewModifier {
    @Binding var work: SensorWork
    let api: API
    var data: Nodes?
    @Binding var error: Error?
    var done: () async -> Void

    func body(content: Content) -> some View {
        content
            .sheet(item: $work.form, onDismiss: { Task { await done() } }) { SensorForm(api: api, places: (data?.nodes ?? []).filter(\.online), sensor: $0.sensor) }
            .confirmationDialog("Gỡ \(work.removing?.name ?? "")?", isPresented: Binding(get: { work.removing != nil }, set: { if !$0 { work.removing = nil } }), titleVisibility: .visible, presenting: work.removing) { one in
                Button("Gỡ", role: .destructive) {
                    Task {
                        do { try await api.perform("DELETE", "/api/sensors/\(one.id)") } catch { self.error = error }
                        await done()
                    }
                }
            } message: { _ in Text("Số đã ghi của cảm biến này cũng bị xoá.") }
    }
}

private struct SensorSection: View {
    var data: Nodes
    var node: Int? // only what is watched there
    @Binding var work: SensorWork

    var body: some View {
        Section {
            ForEach(data.sensors.filter { node == nil || $0.node == node }) { one in
                HStack {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(one.name)
                        Group {
                            Lamp(mark: one.mark, text: one.words)
                            if node == nil, let place = data.nodes.first(where: { $0.id == one.node }) { Text(place.title).foregroundStyle(Color.muted) }
                        }
                        .font(.subheadline)
                    }
                    .accessibilityElement(children: .combine)
                    Spacer()
                    Menu {
                        Button("Sửa", systemImage: "pencil") { work.form = .init(sensor: one) }
                        Button("Gỡ", systemImage: "trash", role: .destructive) { work.removing = one }
                    } label: { Label("Tuỳ chọn cho \(one.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
                }
            }
            if node == nil || data.nodes.contains(where: { $0.id == node && $0.online }) { Button("Thêm cảm biến", systemImage: "plus") { work.form = .init(sensor: .init(node: node ?? 0)) } }
        } header: { TipHeader("Cảm biến", "sensors") } footer: { Text("Hub và Spoke tự theo dõi thiết bị trong mạng của mình: máy còn chạy không, kho lạnh bao nhiêu độ. Có chuyện thì quản trị viên nhận thông báo.") }
    }
}

/// Where, which device, what of it. The device is chosen from those found there, so nobody has to know an address.
private struct SensorForm: View {
    let api: API
    var places: [Nodes.Node]
    @State private var next: Nodes.Sensor
    @Environment(\.dismiss) private var dismiss
    @State private var devices: [Nodes.Device]? // nil while they are looked for
    @State private var problem: String?
    @State private var device = -1 // -1: the address is typed
    @State private var typed = ""
    @State private var numbers: [Nodes.Number] = []
    @State private var number = 0
    @State private var path = ""
    @State private var modbus = false
    @State private var station = "1"
    @State private var register = ""
    @State private var table = "" // empty: as the number of the register tells
    @State private var divide = 1
    @State private var low: String
    @State private var high: String
    @State private var touched = false
    @State private var busy = false
    @State private var error: Error?

    init(api: API, places: [Nodes.Node], sensor: Nodes.Sensor) {
        (self.api, self.places) = (api, places)
        _next = State(initialValue: sensor)
        _low = State(initialValue: Self.text(sensor.low))
        _high = State(initialValue: Self.text(sensor.high))
    }

    private var new: Bool { next.id == 0 }

    var body: some View {
        NavigationStack {
            SoftForm {
                if new { which }
                if !new || next.kind == "online" || !numbers.isEmpty {
                    Section {
                        LabeledContent("Tên gọi") { TextField("Kho lạnh", text: $next.name).multilineTextAlignment(.trailing) }
                        if next.counts {
                            LabeledContent("Đơn vị") { TextField("°C" as String, text: $next.unit).multilineTextAlignment(.trailing).autocorrectionDisabled() }
                            LabeledContent("Báo khi thấp hơn") { TextField("Không", text: $low).multilineTextAlignment(.trailing).keyboardType(.numbersAndPunctuation) }
                            LabeledContent("Báo khi cao hơn") { TextField("Không", text: $high).multilineTextAlignment(.trailing).keyboardType(.numbersAndPunctuation) }
                        }
                    } footer: { if next.counts { Text("Để trống nếu không cần.") } }
                }
                Section { GoButton(title: "Lưu", busy: busy, action: save).disabled(busy || !ready) }
            }
            .onChange(of: [next.name, next.unit, low, high, typed, path, register]) { touched = true }
            .navigationTitle(new ? "Thêm cảm biến" : "Sửa cảm biến").navigationBarTitleDisplayMode(.inline).tip("sensors")
            .cancels(touched, busy: busy)
            .errorAlert($error)
        }
        .task(id: next.node) { if new { await find() } }
    }

    @ViewBuilder
    private var which: some View {
        Section {
            if places.count > 1 { Picker("Ở đâu", selection: $next.node) { ForEach(places) { Text($0.title).tag($0.id) } } }
            if let devices {
                Picker("Thiết bị nào", selection: $device) {
                    ForEach(devices.indices, id: \.self) { i in Text(verbatim: "\([devices[i].camera, devices[i].maker].first { !$0.isEmpty } ?? tr("Chưa rõ hãng")), \(devices[i].address)\(devices[i].modbus == true ? ", Modbus" : "")").tag(i) }
                    Text("Nhập địa chỉ").tag(-1)
                }
                .pickerStyle(.navigationLink)
                if device < 0 { LabeledContent("Địa chỉ trong mạng đó") { TextField("192.168.1.50", text: $typed).multilineTextAlignment(.trailing).keyboardType(.numbersAndPunctuation).autocorrectionDisabled() } }
            } else { HStack(spacing: 12) { ProgressView(); Text("Đang tìm thiết bị trong mạng, khoảng 10 giây") } }
        } footer: {
            if let problem { Text(problem) } else if let devices { if devices.isEmpty { Text("Không thấy thiết bị nào. Bạn vẫn nhập được địa chỉ.") } else { Text("Thấy \(devices.count) thiết bị. Thiết bị đổi địa chỉ thì app tự tìm lại.") } }
        }
        .onChange(of: [address, path, station, register, table, "\(modbus)"]) { (numbers, divide) = ([], 1) }
        Section {
            Picker("Theo dõi gì", selection: Binding(get: { modbus ? "modbus" : next.kind }, set: { (modbus, next.kind) = ($0 == "modbus", $0 == "modbus" ? "number" : $0); if modbus { preferModbus() } })) {
                Text("Thiết bị còn hoạt động không").tag("online")
                Text("Một số đo, như nhiệt độ").tag("number")
                Text("Một số đo qua Modbus, như đồng hồ điện").tag("modbus")
            }
            .pickerStyle(.inline).labelsHidden()
        } header: { Text("Theo dõi gì") } footer: { if modbus { Text("App chỉ đọc, không bao giờ ghi vào máy. Đồng hồ điện Eastron, Chint, ABB, Orno và inverter điện mặt trời theo SunSpec thì tự hiện số đo.") } else if next.kind == "number" { Text("Dùng được với thiết bị trả lời JSON qua HTTP trong mạng, như Shelly và Tasmota.") } }
        Section { NavigationLink("Mở cổng thiết bị") { SettingsPage(api: api, now: .gadgets) } } footer: { Text("Cảm biến cửa, rò nước, khói và thiết bị Zigbee thì nối qua cổng thiết bị.") }
        if next.kind == "number" {
            Section {
                Button { read() } label: { if busy { ProgressView() } else { Text("Đọc thử") } }.disabled(busy || address.isEmpty)
                if !numbers.isEmpty {
                    Picker(modbus && !register.isEmpty ? "Số nào giống trên màn hình của thiết bị" : "Theo dõi số nào", selection: $number) {
                        ForEach(numbers.indices, id: \.self) { i in
                            let one = numbers[i].divided(by: divide)
                            Text(verbatim: "\(one.name): \(one.value.formatted(.number.precision(.fractionLength(0 ... 2)))) \(one.unit ?? "")").tag(i)
                        }
                    }
                    .pickerStyle(.navigationLink)
                    .onChange(of: number) { pick(number) }
                    if modbus, !register.isEmpty, !["coil", "discrete"].contains(table) {
                        Picker("Chia cho", selection: $divide) { ForEach([1, 10, 100, 1000], id: \.self) { Text(verbatim: String($0)).tag($0) } }
                            .onChange(of: divide) { pick(number) }
                        Text("Nhiều máy gửi 2301 để nói 230,1.").font(.subheadline).foregroundStyle(Color.muted)
                    }
                }
                if modbus {
                    LabeledContent("Số trạm") { TextField("1" as String, text: $station).multilineTextAlignment(.trailing).keyboardType(.numberPad) }
                    DisclosureGroup("Thiết bị loại khác") {
                        LabeledContent("Số thanh ghi") { TextField("40101" as String, text: $register).multilineTextAlignment(.trailing).keyboardType(.numberPad) }
                        Picker("Bảng", selection: $table) {
                            Text("Theo số thanh ghi").tag("")
                            ForEach([("holding", "Holding (4x)"), ("input", "Input (3x)"), ("discrete", "Discrete (1x)"), ("coil", "Coil (0x)")], id: \.0) { Text(verbatim: $0.1).tag($0.0) }
                        }
                        Text("Xem trong tài liệu của thiết bị.").font(.subheadline).foregroundStyle(Color.muted)
                    }
                    HelpLink("modbus")
                } else {
                    DisclosureGroup("Thiết bị loại khác") {
                        LabeledContent("Đường dẫn tới số đo") { TextField("/rpc/Shelly.GetStatus" as String, text: $path).multilineTextAlignment(.trailing).textInputAutocapitalization(.never).autocorrectionDisabled() }
                    }
                }
            } footer: { Text(modbus ? "Số trạm thường là 1. Có bộ chuyển RS485 thì mỗi thiết bị một số." : "Đường dẫn để trống với Shelly và Tasmota.") }
        }
    }

    private var address: String { let list = devices ?? []; return list.indices.contains(device) ? list[device].address : typed.trimmingCharacters(in: .whitespaces) }

    /// A limit that isn't a number must not be dropped in silence.
    private var ready: Bool {
        !next.name.trimmingCharacters(in: .whitespaces).isEmpty && (!new || !address.isEmpty && (next.kind == "online" || !numbers.isEmpty))
            && (!next.counts || [low, high].allSatisfy { $0.trimmingCharacters(in: .whitespaces).isEmpty || Self.figure($0) != nil })
    }

    private static func figure(_ text: String) -> Double? { Double(text.trimmingCharacters(in: .whitespaces).replacing(",", with: ".")) }
    private static func text(_ value: Double?) -> String { value.map { $0.formatted(.number.grouping(.never)) } ?? "" }

    private func find() async {
        (devices, problem, device, numbers) = (nil, nil, -1, [])
        do {
            let found: [Nodes.Device] = try await api.get("/api/nodes/\(next.node)/devices")
            (devices, device) = (found, found.isEmpty ? -1 : 0)
            if modbus { preferModbus() }
        } catch where !error.isCancellation { (devices, problem) = ([], error.localizedDescription) } catch {}
    }

    /// A device that speaks Modbus is the likely one, unless an address is typed.
    private func preferModbus() {
        if let devices, devices.indices.contains(device), devices[device].modbus != true, let i = devices.firstIndex(where: { $0.modbus == true }) { device = i }
    }

    private func pick(_ i: Int) {
        guard numbers.indices.contains(i) else { return }
        let one = numbers[i].divided(by: divide)
        (number, next.path, next.field, next.unit) = (i, one.path, one.field, one.unit ?? Nodes.unit(of: one.field))
    }

    private func read() {
        hideKeyboard()
        busy = true
        Task {
            defer { busy = false }
            do {
                let place = ["modbus:\(station.trimmingCharacters(in: .whitespaces))"] + (register.isEmpty ? [] : [table, register].filter { !$0.isEmpty })
                numbers = try await api.send("POST", "/api/nodes/\(next.node)/numbers", ["address": address, "path": modbus ? place.joined(separator: "/") : path.trimmingCharacters(in: .whitespaces)])
                divide = 1
                pick(modbus ? 0 : numbers.firstIndex { !Nodes.unit(of: $0.field).isEmpty } ?? 0)
            } catch { self.error = error }
        }
    }

    private func save() {
        if new {
            next.address = address
            next.mac = devices.flatMap { $0.indices.contains(device) ? $0[device].mac : nil } ?? ""
        }
        (next.low, next.high) = (Self.figure(low), Self.figure(high))
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform(new ? "POST" : "PUT", new ? "/api/sensors" : "/api/sensors/\(next.id)", next); dismiss() } catch { self.error = error }
        }
    }
}
