import Charts
import SwiftUI

/// How the cameras have been doing. A figure that is nil was not measured, which is never the same as zero.
nonisolated struct Monitor: Codable {
    nonisolated struct Point: Codable {
        var at: Int
        var up: Double // share of the checks that the camera answered
        var answer: Double? // milliseconds
        var video: Double? // bits a second, as the next two
        var sent: Double?
        var received: Double?
    }

    nonisolated struct SNMP: Codable, Equatable {
        var version = "3"
        var port = 161
        var username = ""
        var auth = "SHA"
        var privacy = "AES"
        var uptime = 0
        var error = ""
    }

    nonisolated struct Destination: Codable, Identifiable {
        nonisolated struct Remote: Codable { var ip: String; var sent: Double; var received: Double; var last: Int }

        var country: String // two letters, or empty when the server does not know
        var abroad: Bool
        var sent: Double // bytes
        var received: Double
        var addresses: Int
        var top: [Remote]
        var id: String { country }
        var name: String { country.isEmpty ? tr("Chưa rõ nước") : Locale.current.localizedString(forRegionCode: country) ?? country }
    }

    nonisolated struct Row: Codable, Identifiable {
        var id: String
        var name: String
        var host: String
        var node: Int? // the spoke it is behind, 0 for the server's own network
        var state: String // good, trouble, lost, or unknown before the first check
        var reasons: [String]?
        var bridged: Bool
        var checked: Int
        var answer: Double?
        var up: Double?
        var video: Double?
        var sent: Double?
        var received: Double?
        var source = "" // what counts the two above: snmp, unifi, or nothing yet
        var signal: Int? // of the Wi-Fi, in dBm
        var snmp: SNMP?
        var points: [Point]?
        var destinations: [Destination]?
        var tracked = false // known well enough to match it with the router's reports

        var counted: Bool { !source.isEmpty || (points ?? []).contains { $0.sent != nil } }

        static let states = ["lost", "trouble", "unknown", "good"]
        var condition: (String, String) {
            switch state {
            case "lost": (tr("Mất kết nối"), "wifi.slash")
            case "trouble": (tr("Cần xem"), "exclamationmark.triangle")
            case "good": (tr("Ổn định"), "checkmark.circle")
            default: (tr("Chưa đo"), "ellipsis.circle")
            }
        }
        var words: String { (reasons ?? []).isEmpty ? condition.0 : (reasons ?? []).joined(separator: ", ") }
        /// Without any nothing is said: the router may not have told everything.
        var abroad: [Destination] { (destinations ?? []).filter(\.abroad) }
        /// Only what is known.
        var figures: [Figure] {
            var list: [Figure] = []
            if let answer { list.append(Figure(symbol: "gauge.with.needle", name: tr("Trả lời"), text: Monitor.delay(answer), part: answer / 5, wrong: answer > 500)) }
            if let up { list.append(Figure(symbol: "powerplug", name: tr("Có kết nối"), text: Monitor.share(up), part: up * 100, wrong: up < 0.99)) }
            for (symbol, name, speed) in counted ? [("arrow.up", tr("Gửi"), sent), ("arrow.down", tr("Nhận"), received)] : [("waveform.path.ecg", tr("Hình"), video)] {
                if let speed { list.append(Figure(symbol: symbol, name: name, text: Monitor.speed(speed), part: 100)) }
            }
            if let signal, signal != 0 { list.append(Figure(symbol: "wifi", name: "Wi-Fi", text: "\(signal) dBm", part: Double(signal + 95) / 45 * 100, wrong: signal < -75)) }
            if !abroad.isEmpty { list.append(Figure(symbol: "globe", name: tr("Nước ngoài"), text: "\(abroad.count)", part: 100, wrong: true)) }
            return list
        }
    }

    var from: Int
    var until: Int
    var cameras: [Row]
    var router: Router?
    var flows: Flows?

    /// Those of one place that are lost or need a look.
    func wrong(at node: Int) -> [Row] { sorted.filter { ($0.node ?? 0) == node && ["lost", "trouble"].contains($0.state) } }
    /// Those with a problem first.
    var sorted: [Row] {
        func rank(_ row: Row) -> Int { Row.states.firstIndex(of: row.state) ?? 2 }
        return cameras.sorted { (rank($0), $0.name) < (rank($1), $1.name) }
    }

    static func volume(_ bytes: Double) -> String {
        let (value, unit) = bytes >= 1e9 ? (bytes / 1e9, "GB") : bytes >= 1e6 ? (bytes / 1e6, "MB") : ((bytes / 1e3).rounded(.up), "KB")
        return "\(value.formatted(.number.precision(.fractionLength(0 ... 1)))) \(unit)"
    }

    /// Why no destination is shown. It never means that there is none.
    func silence(_ row: Row) -> String {
        guard row.tracked else { return tr("Chưa nhận ra card mạng của camera này, nên chưa ghép được với dữ liệu của router.") }
        guard let flows, flows.hours > 0 else { return tr("Chưa có dữ liệu từ router, nên chưa biết camera này gửi đi đâu.") }
        return tr("Router chưa báo kết nối Internet nào của camera này. Router có gửi dữ liệu trong \(String(flows.hours)) trên \(String((until - from) / 3600)) giờ.")
    }

    /// Bits a second, as internet plans count them.
    static func speed(_ bits: Double?) -> String {
        guard let bits else { return tr("Chưa rõ") }
        return bits >= 1e6 ? "\((bits / 1e6).formatted(.number.precision(.fractionLength(0 ... 1)))) Mbps" : "\((bits / 1e3).formatted(.number.precision(.fractionLength(0)))) kbps"
    }

    static func delay(_ ms: Double?) -> String {
        guard let ms else { return tr("Chưa rõ") }
        return ms < 1 ? "< 1 ms" : "\(ms.formatted(.number.precision(.fractionLength(0)))) ms"
    }

    static func share(_ part: Double?) -> String { part?.formatted(.percent.precision(.fractionLength(0 ... 2))) ?? tr("Chưa rõ") }
}

/// Every camera as a round button, those with a problem first. Pressing one opens its figures below.
struct CameraHealth: View {
    var monitor: Monitor
    var places: [Nodes.Node]
    @Binding var chosen: String?
    var watch, more: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 88), spacing: 12, alignment: .top)], spacing: 16) { ForEach(monitor.sorted) { lens($0) } }.padding(16)
            if let row = monitor.cameras.first(where: { $0.id == chosen }) {
                Divider()
                about(row).padding(16)
            }
        }
    }

    private func lens(_ row: Monitor.Row) -> some View {
        let sign = ["lost", "trouble"].contains(row.state) ? row.condition.1 : row.abroad.isEmpty ? nil : "globe"
        return Button { chosen = chosen == row.id ? nil : row.id } label: {
            VStack(spacing: 8) {
                Disc(symbol: "web.camera.fill", state: row.state, size: 56)
                    .overlay(alignment: .topTrailing) { if let sign { Flag(symbol: sign, state: row.state) } }
                    .padding(5).overlay { if chosen == row.id { Circle().strokeBorder(.tint, lineWidth: 2) } }
                Text(row.name).font(.caption.weight(.semibold)).multilineTextAlignment(.center).lineLimit(2)
            }
            .frame(maxWidth: .infinity).contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(row.name), \(row.words)\(row.abroad.isEmpty ? "" : ", " + tr("có kết nối ra nước ngoài"))").accessibilityAddTraits(chosen == row.id ? .isSelected : [])
    }

    private func about(_ row: Monitor.Row) -> some View {
        let place = places.count > 1 ? places.first { $0.id == (row.node ?? 0) }?.title : nil, points = row.points ?? []
        return VStack(alignment: .leading, spacing: 12) {
            CardHead(title: row.name, words: [row.words, place].compactMap(\.self).joined(separator: " · "), symbol: row.condition.1, state: row.state) { chosen = nil }
            Figures(row: row)
            if !points.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    strip(points).frame(height: 10).accessibilityElement().accessibilityLabel("Kết nối").accessibilityValue(Monitor.share(points.map(\.up).reduce(0, +) / Double(points.count)))
                    Text("24 giờ qua").font(.caption).foregroundStyle(Color.muted).accessibilityHidden(true)
                }
            }
            WideButton(title: "Mở camera") { watch(row.id) }
            WideButton(title: "Xem chi tiết") { more(row.id) }
        }
    }

    /// When it answered, when it did not, and empty where nobody asked.
    private func strip(_ points: [Monitor.Point]) -> some View {
        Canvas { context, size in
            let span = Double(max(1, monitor.until - monitor.from))
            for point in points {
                let x = Double(point.at - monitor.from) / span * size.width
                context.fill(Path(CGRect(x: x, y: 0, width: size.width / 96 + 0.5, height: size.height)), with: point.up == 1 ? .style(.tint.opacity(0.6)) : .color(point.up > 0 ? .alert : Monitor.Row.red))
            }
        }
        .clipShape(.capsule)
    }
}

/// The figures of one camera as rings, and where it sends to when that is known.
private struct Figures: View {
    var row: Monitor.Row

    var body: some View {
        let figures = row.figures
        if !figures.isEmpty { LazyVGrid(columns: [GridItem(.adaptive(minimum: 84), spacing: 8)], spacing: 12) { ForEach(figures.indices, id: \.self) { FigureRing(one: figures[$0]) } } }
        if !row.abroad.isEmpty { Label("Có kết nối tới \(row.abroad.map(\.name).joined(separator: ", "))", systemImage: "globe").font(.subheadline) }
    }
}

/// What a card under the round pictures begins with.
struct CardHead: View {
    var title, words, symbol, state: String
    var close: () -> Void

    var body: some View {
        HStack(alignment: .top) {
            VStack(alignment: .leading, spacing: 4) {
                Text(title).font(.headline).accessibilityAddTraits(.isHeader)
                Label(words, systemImage: symbol).font(.subheadline).foregroundStyle(Monitor.Row.colour(state))
            }
            Spacer()
            Button(action: close) { Label("Đóng", systemImage: "xmark").labelStyle(.iconOnly).frame(width: 44, height: 44).contentShape(.rect) }.buttonStyle(.plain).padding(.top, -10).padding(.trailing, -12)
        }
    }
}

struct WideButton: View {
    var title: LocalizedStringKey
    var action: () -> Void

    var body: some View { Button(action: action) { Text(title).frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered) }
}

extension Monitor.Row {
    static let red = Color(light: 0xB3261E, dark: 0xFF8A80), amber = Color(light: 0x805000, dark: 0xF2C46D)
    var colour: Color { Self.colour(state) }
    static func colour(_ state: String) -> Color { state == "lost" ? Self.red : state == "trouble" ? Self.amber : state == "good" ? Color(light: 0x2E6B34, dark: 0x8FD694) : .muted }
}

/// One camera over time.
struct MonitoredCamera: View {
    let api: API
    var id: String
    @State var data: Monitor? // what the page before knew, so that something shows at once
    @State private var days = 1
    @State private var failed: String?
    @State private var editing = false
    @State private var watching: Camera?
    @State private var error: Error?

    var body: some View {
        page
            .navigationBarTitleDisplayMode(.inline)
            .navigationDestination(item: $watching) { CameraView(api: api, camera: $0) }
            .task(id: days) { repeat { await reload() } while (try? await Task.sleep(for: .seconds(30))) != nil }
            .errorAlert($error)
    }

    /// What is shown stays when an answer fails; the next one comes soon.
    private func reload() async {
        let asked = days
        do {
            let got: Monitor = try await api.get("/api/monitor?days=\(asked)")
            if asked == days { (data, failed) = (got, nil) }
        } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }

    @ViewBuilder
    private var page: some View {
        if let data, let row = data.cameras.first(where: { $0.id == id }) {
            let points = row.points ?? []
            SoftList {
                Section {
                    Label { Text(row.words) } icon: { Image(systemName: row.condition.1).foregroundStyle(row.colour) }.font(.headline)
                    Figures(row: row)
                    if row.state == "lost" { HelpLink("camera-lost") }
                    if let problem = row.snmp?.error, !problem.isEmpty { Label(problem, systemImage: "exclamationmark.triangle") }
                    DisclosureGroup("Thông số khác") {
                        VStack(spacing: 12) {
                            LabeledContent("Địa chỉ", value: row.host)
                            LabeledContent("Đo lần cuối", value: row.checked > 0 ? ago(row.checked) : tr("Chưa đo"))
                            if row.counted {
                                LabeledContent("Hình tới máy chủ", value: Monitor.speed(row.video))
                                if !row.source.isEmpty { LabeledContent("Lưu lượng đo bởi", value: row.source == "snmp" ? "SNMP" : "UniFi") }
                                if let snmp = row.snmp, snmp.uptime > 0 { LabeledContent("Bật liên tục từ", value: ago(Int(Date().timeIntervalSince1970) - snmp.uptime)) }
                            }
                        }
                    }
                    Button("Mở camera") { Task { do { let all: [Camera] = try await api.get("/api/cameras"); watching = all.first { $0.id == id } } catch { self.error = error } } }
                    if !row.bridged { Button(row.snmp == nil ? "Thiết lập SNMP" : "Sửa SNMP") { editing = true } }
                    if !row.counted, data.router == nil { NavigationLink("Kết nối UniFi") { RouterView(api: api) } }
                } footer: {
                    if row.bridged { Text("Camera này đi qua một cầu nối trên máy chủ, nên số liệu kết nối là của cầu nối.") }
                    else if !row.counted { Text("SNMP cho biết tổng lưu lượng camera gửi và nhận. Nhiều camera gia đình không có SNMP.") }
                }
                Section("Theo thời gian") {
                    Picker("Khoảng thời gian", selection: $days) {
                        Text("24 giờ qua").tag(1)
                        Text("7 ngày qua").tag(7)
                    }
                    .pickerStyle(.segmented)
                    if let failed { Label(failed, systemImage: "wifi.slash") }
                }
                if points.isEmpty {
                    Text("Chưa có số liệu. Lần đo đầu tiên có trong vòng một phút.").foregroundStyle(Color.muted)
                } else {
                    Section("Kết nối") { presence(points, data) }
                    if row.counted {
                        chart("Lưu lượng của camera", points, data, [(tr("Gửi"), \.sent), (tr("Nhận"), \.received)], Monitor.speed)
                    } else {
                        chart("Hình tới máy chủ", points, data, [(tr("Hình"), \.video)], Monitor.speed)
                    }
                    chart("Thời gian trả lời", points, data, [(tr("Trả lời"), \.answer)], Monitor.delay)
                }
                whereTo(row, data)
            }
            .navigationTitle(row.name)
            .refreshable { await reload() }
            .sheet(isPresented: $editing) { SNMPForm(api: api, row: row, done: reload) }
        } else if data != nil {
            ContentUnavailableView("Camera này không còn nữa.", systemImage: "web.camera")
        } else if let failed {
            ContentUnavailableView { Label("Chưa tải được dữ liệu", systemImage: "wifi.slash") } description: { Text(failed) } actions: { Button("Thử lại") { Task { await reload() } }.prominent() }
        } else { ProgressView() }
    }

    /// Where the camera sends to on the internet. Without reports from the router nothing is known, and that is what it says.
    private func whereTo(_ row: Monitor.Row, _ data: Monitor) -> some View {
        Section {
            if data.flows == nil {
                Text("Chưa biết camera gửi dữ liệu tới IP hay nước nào, vì dữ liệu đó đi thẳng qua router.").foregroundStyle(Color.muted)
                NavigationLink("Nhận dữ liệu từ router") { RouterView(api: api) }
            } else if (row.destinations ?? []).isEmpty { Text(data.silence(row)).foregroundStyle(Color.muted) }
            ForEach(row.destinations ?? []) { place in
                DisclosureGroup {
                    ForEach(place.top, id: \.ip) { remote in
                        VStack(alignment: .leading) {
                            Text(verbatim: remote.ip).font(.subheadline.monospaced())
                            Text("Gửi \(Monitor.volume(remote.sent)), nhận \(Monitor.volume(remote.received)), lần cuối \(ago(remote.last))").font(.subheadline).foregroundStyle(Color.muted)
                        }
                    }
                    if place.addresses > place.top.count { Text("Và \(String(place.addresses - place.top.count)) địa chỉ khác").font(.subheadline).foregroundStyle(Color.muted) }
                } label: {
                    VStack(alignment: .leading) {
                        Text(place.name + (place.abroad ? " (\(tr("Nước ngoài")))" : ""))
                        Text("Gửi \(Monitor.volume(place.sent)), nhận \(Monitor.volume(place.received))").font(.subheadline).foregroundStyle(Color.muted)
                    }
                }
            }
        } header: { Text("Kết nối ra Internet") } footer: {
            if let flows = data.flows {
                Text("Kết nối ra Internet do router báo, chỉ tính IPv4. Nước được tra trong máy chủ này theo địa chỉ IP, nên có thể sai với dịch vụ có máy chủ ở nhiều nước.")
                if flows.sampled > 1 { Text("Router chỉ báo khoảng 1 trong \(String(flows.sampled)) kết nối, nên có thể sót.") }
            }
        }
    }

    private func date(_ at: Int) -> Date { Date(timeIntervalSince1970: TimeInterval(at)) }

    /// One bar over the whole time: answered, partly answered, lost, and empty where nothing was measured.
    private func presence(_ points: [Monitor.Point], _ data: Monitor) -> some View {
        let step = (data.until - data.from) / 96
        return VStack(alignment: .leading, spacing: 8) {
            Chart(points, id: \.at) { point in
                RectangleMark(xStart: .value("Từ", date(point.at)), xEnd: .value("Đến", date(point.at + step)), yStart: .value("", 0), yEnd: .value("", point.up == 1 ? 1 : max(0.35, point.up)))
                    .foregroundStyle(point.up == 1 ? AnyShapeStyle(.tint) : point.up > 0 ? AnyShapeStyle(Color.alert) : AnyShapeStyle(Color.primary))
            }
            .chartXScale(domain: date(data.from) ... date(data.until)).chartYScale(domain: 0 ... 1).chartYAxis(.hidden)
            .frame(height: 64)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Kết nối")
            .accessibilityValue(Monitor.share(points.map(\.up).reduce(0, +) / Double(points.count)))
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 14) { key }
                VStack(alignment: .leading) { key }
            }
            .font(.caption).foregroundStyle(Color.muted).accessibilityHidden(true)
        }
    }

    @ViewBuilder
    private var key: some View {
        Label { Text("Có kết nối") } icon: { Image(systemName: "square.fill").foregroundStyle(.tint) }
        Label { Text("Chập chờn") } icon: { Image(systemName: "square.fill").foregroundStyle(Color.alert) }
        Label { Text("Bị mất") } icon: { Image(systemName: "square.fill").foregroundStyle(Color.primary) }
    }

    private func chart(_ title: LocalizedStringKey, _ points: [Monitor.Point], _ data: Monitor, _ series: [(String, KeyPath<Monitor.Point, Double?>)], _ unit: @escaping (Double?) -> String) -> Trend {
        Trend(title: Text(title), from: data.from, until: data.until, series: series.map { one in (one.0, points.map { ($0.at, $0[keyPath: one.1]) }) }, unit: unit)
    }
}

/// A line for each series over one scale, or nothing when nothing was measured.
struct Trend: View {
    var title: Text
    var from, until: Int
    var series: [(String, [(Int, Double?)])]
    var unit: (Double?) -> String
    @Environment(Session.self) private var session

    private struct Dot: Identifiable {
        var id: Int
        var run: String // a line stops where nothing was measured
        var at: Date
        var value: Double
        var series: String
    }

    var body: some View {
        let dots = dots
        if let top = dots.map(\.value).max(), let bottom = dots.map(\.value).min() {
            Section {
                Chart(dots) { dot in
                    LineMark(x: .value("Lúc", dot.at), y: .value("", dot.value), series: .value("", dot.run)).foregroundStyle(by: .value("", dot.series)).lineStyle(by: .value("", dot.series))
                }
                .chartXScale(domain: date(from) ... date(until))
                .chartYScale(domain: min(0, bottom) ... max(1, top))
                .chartYAxis { AxisMarks(values: .automatic(desiredCount: 3)) { mark in AxisGridLine(); AxisValueLabel { Text(unit(mark.as(Double.self))) } } }
                .chartForegroundStyleScale(domain: series.map(\.0), range: [session.accent, Color.primary].prefix(series.count).map(\.self))
                .chartLegend(series.count > 1 ? .visible : .hidden)
                .frame(height: 170)
                Text(bottom < 0 ? "Từ \(unit(bottom)) đến \(unit(top))" : "Cao nhất \(unit(top))").font(.subheadline).foregroundStyle(Color.muted) // below 0 in a freezer
            } header: { title }
        }
    }

    private func date(_ at: Int) -> Date { Date(timeIntervalSince1970: TimeInterval(at)) }

    private var dots: [Dot] {
        var dots: [Dot] = [], run = 0
        for (name, points) in series {
            run += 1
            for (at, value) in points {
                if let value { dots.append(Dot(id: dots.count, run: "\(run)", at: date(at), value: value, series: name)) } else { run += 1 }
            }
        }
        return dots
    }
}

private struct SNMPForm: View {
    let api: API
    var row: Monitor.Row
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var now: Monitor.SNMP
    @State private var authKey = ""
    @State private var privKey = ""
    @State private var community = ""
    @State private var busy = false
    @State private var stopping = false
    @State private var error: Error?

    nonisolated private struct Settings: Encodable { var version: String, port: Int, username: String, authKey: String, auth: String, privKey: String, privacy: String, community: String }

    init(api: API, row: Monitor.Row, done: @escaping () async -> Void) {
        (self.api, self.row, self.done) = (api, row, done)
        _now = State(initialValue: row.snmp ?? .init())
    }

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    Picker("Phiên bản", selection: $now.version) {
                        Text("SNMP 3, có mã hoá").tag("3")
                        Text("SNMP 2c").tag("2c")
                    }
                    LabeledContent("Cổng mạng") { TextField("161", value: $now.port, format: .number.grouping(.never)).keyboardType(.numberPad).multilineTextAlignment(.trailing) }
                } header: {
                    Text("SNMP là cách nhiều thiết bị mạng báo số liệu của mình. Hãy bật SNMP trong trang của camera trước, rồi nhập đúng thông tin ở đó. Buddy Vision chỉ đọc, không đổi gì trên camera.").textCase(nil)
                }
                Section {
                    if now.version == "3" {
                        TextField("Tên người dùng SNMP", text: $now.username).textInputAutocapitalization(.never).autocorrectionDisabled()
                        SecureField("Mật khẩu xác thực", text: $authKey)
                        Picker("Kiểu xác thực", selection: $now.auth) { Text("SHA").tag("SHA"); Text("SHA-256").tag("SHA256"); Text("MD5").tag("MD5") }
                        SecureField("Mật khẩu mã hoá", text: $privKey)
                        Picker("Kiểu mã hoá", selection: $now.privacy) { Text("AES").tag("AES"); Text("DES").tag("DES") }
                    } else {
                        SecureField("Mật khẩu đọc (community)", text: $community)
                    }
                    Button {
                        run { try await api.perform("PUT", "/api/cameras/\(row.id)/snmp", Settings(version: now.version, port: now.port, username: now.username.trimmingCharacters(in: .whitespaces), authKey: authKey, auth: now.auth, privKey: privKey, privacy: now.privacy, community: community)) }
                    } label: { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text("Thử và lưu").frame(maxWidth: .infinity, minHeight: 30) } }
                    .prominent().disabled(busy || !(1 ... 65535).contains(now.port) || missing)
                } footer: {
                    VStack(alignment: .leading, spacing: 8) {
                        if now.version == "3" { Text("Mỗi mật khẩu có ít nhất 8 ký tự.") } else { Text("Community giống như mật khẩu để đọc số liệu.") }
                        if row.snmp != nil { Text("Để trống mật khẩu nếu không đổi.") }
                        if now.version != "3" { Text("Phiên bản 2c gửi community không mã hoá trong mạng nhà. Chỉ dùng khi camera không có phiên bản 3, và đừng dùng lại mật khẩu khác.") }
                    }
                }
                if row.snmp != nil { Button("Tắt SNMP", role: .destructive) { stopping = true }.removes() }
            }
            .navigationTitle("SNMP của \(row.name)").navigationBarTitleDisplayMode(.inline)
            .cancels(now != (row.snmp ?? .init()) || !(authKey + privKey + community).isEmpty, busy: busy)
            .confirmationDialog("Tắt SNMP của \(row.name)?", isPresented: $stopping, titleVisibility: .visible) {
                Button("Tắt SNMP", role: .destructive) { run { try await api.perform("DELETE", "/api/cameras/\(row.id)/snmp") } }
            } message: { Text("Bạn phải nhập lại mật khẩu nếu muốn bật lại.") }
            .errorAlert($error)
        }
    }

    /// As the server asks: secrets that are already kept may stay empty.
    private var missing: Bool {
        if let old = row.snmp, old.version == now.version, old.username == now.username { return false }
        return now.version == "3" ? now.username.isEmpty || authKey.count < 8 || privKey.count < 8 : community.isEmpty
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work(); await done(); dismiss() } catch { self.error = error }
        }
    }
}
