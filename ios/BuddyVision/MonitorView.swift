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
    }

    var from: Int
    var until: Int
    var cameras: [Row]
    var router: Router?
    var flows: Flows?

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

struct MonitorView: View {
    let api: API
    @State private var days = 1
    @State private var shown = 1 // the days that the numbers are about
    @State private var data: Monitor?
    @State private var failed: String?

    var body: some View {
        SoftList {
            Section {
                Picker("Khoảng thời gian", selection: $days) {
                    Text("24 giờ qua").tag(1)
                    Text("7 ngày qua").tag(7)
                }
                .pickerStyle(.segmented)
            } footer: { if let data, !data.cameras.isEmpty { Text(summary(data)) } }
            if data != nil, let failed { Label(failed, systemImage: "wifi.slash") }
            if data != nil, shown != days, failed == nil { HStack { ProgressView(); Text("Đang tải số liệu") } }
            if let data {
                Section {
                    ForEach(data.cameras.sorted { (rank($0), $0.name) < (rank($1), $1.name) }) { row in
                        NavigationLink { MonitoredCamera(api: api, id: row.id, data: $data, days: days) { await load() } } label: { line(row) }
                    }
                } footer: {
                    let abroad = data.cameras.filter { $0.destinations?.contains(where: \.abroad) == true }.map(\.name)
                    if !abroad.isEmpty { Text("Có kết nối ra nước ngoài: \(abroad.joined(separator: ", ")).") }
                }
                Section {
                    ForEach([data.router?.error, data.flows?.error].compactMap(\.self).filter { !$0.isEmpty }, id: \.self) { Label($0, systemImage: "exclamationmark.triangle") }
                    NavigationLink("Mở cài đặt router") { RouterView(api: api) }
                    DisclosureGroup("Số liệu router có gì") {
                        VStack(alignment: .leading, spacing: 8) {
                            if data.router == nil { Text("Nhà dùng UniFi thì biết được lưu lượng của mọi camera, kể cả camera không có SNMP.") }
                            if let flows = data.flows {
                                Text("Kết nối ra Internet do router báo, chỉ tính IPv4. Nước được tra trong máy chủ này theo địa chỉ IP, nên có thể sai với dịch vụ có máy chủ ở nhiều nước.")
                                if flows.sampled > 1 { Text("Router chỉ báo khoảng 1 trong \(String(flows.sampled)) kết nối, nên có thể sót.") }
                            } else { Text("Chưa biết camera gửi dữ liệu tới IP hay nước nào, vì dữ liệu đó đi thẳng qua router.") }
                        }
                        .font(.subheadline).foregroundStyle(Color.muted)
                    }
                    HelpLink(.monitor)
                }
            }
        }
        .overlay {
            if data == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa tải được dữ liệu", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
                } else { ProgressView() }
            }
        }
        .navigationTitle("Giám sát camera").navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .task(id: days) {
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(30))
            }
        }
    }

    private func rank(_ row: Monitor.Row) -> Int { Monitor.Row.states.firstIndex(of: row.state) ?? 2 }

    private func line(_ row: Monitor.Row) -> some View {
        Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(row.name).font(.headline)
                Text((row.reasons ?? []).isEmpty ? row.condition.0 : (row.reasons ?? []).joined(separator: ", ")).font(.subheadline)
                Text("Trả lời \(Monitor.delay(row.answer)), hình \(Monitor.speed(row.video))").font(.subheadline).foregroundStyle(Color.muted)
            }
        } icon: { Image(systemName: row.condition.1).foregroundStyle(row.state == "good" ? AnyShapeStyle(.tint) : AnyShapeStyle(.primary)) }
    }

    private func summary(_ data: Monitor) -> String {
        let count = { (state: String) in data.cameras.count { $0.state == state } }
        let said = [count("lost") > 0 ? tr("\(count("lost")) mất kết nối") : nil, count("trouble") > 0 ? tr("\(count("trouble")) cần xem") : nil,
                    count("unknown") > 0 ? tr("\(count("unknown")) chưa đo") : nil, count("good") > 0 ? tr("\(count("good")) ổn định") : nil].compactMap(\.self).joined(separator: ", ")
        return tr("\(data.cameras.count) camera: \(said). Máy chủ đang nhận \(Monitor.speed(data.cameras.compactMap(\.video).reduce(0, +))) hình.")
    }

    private func load() async {
        let asked = days
        do {
            let got: Monitor = try await api.get("/api/monitor?days=\(asked)")
            if asked == days { (data, shown, failed) = (got, asked, nil) }
        } catch where !error.isCancellation { failed = error.localizedDescription } catch {}
    }
}

private struct MonitoredCamera: View {
    let api: API
    var id: String
    @Binding var data: Monitor?
    var days: Int
    var reload: () async -> Void
    @Environment(Session.self) private var session
    @State private var editing = false

    private struct Dot: Identifiable {
        var id: Int
        var run: String // a line stops where nothing was measured
        var at: Date
        var value: Double
        var series: String
    }

    var body: some View {
        if let data, let row = data.cameras.first(where: { $0.id == id }) {
            let points = row.points ?? []
            SoftList {
                Section {
                    Label((row.reasons ?? []).isEmpty ? row.condition.0 : (row.reasons ?? []).joined(separator: ", "), systemImage: row.condition.1).font(.headline)
                    LabeledContent("Trả lời", value: Monitor.delay(row.answer))
                    LabeledContent("Có kết nối", value: Monitor.share(row.up))
                    DisclosureGroup("Số liệu chi tiết") {
                        VStack(spacing: 12) {
                            LabeledContent("Hình tới máy chủ", value: Monitor.speed(row.video))
                            if row.counted {
                                LabeledContent("Camera gửi đi", value: Monitor.speed(row.sent))
                                LabeledContent("Camera nhận về", value: Monitor.speed(row.received))
                                if !row.source.isEmpty { LabeledContent("Lưu lượng đo bởi", value: row.source == "snmp" ? "SNMP" : "UniFi") }
                                if let signal = row.signal { LabeledContent("Sóng Wi-Fi", value: "\(signal >= -60 ? tr("Tốt") : signal >= -70 ? tr("Vừa") : tr("Yếu")), \(signal) dBm") }
                                if let snmp = row.snmp, snmp.uptime > 0 { LabeledContent("Bật liên tục từ", value: ago(Int(Date().timeIntervalSince1970) - snmp.uptime)) }
                            }
                            LabeledContent("Địa chỉ", value: row.host)
                            LabeledContent("Đo lần cuối", value: row.checked > 0 ? ago(row.checked) : tr("Chưa đo"))
                        }
                    }
                } footer: { if row.bridged { Text("Camera này đi qua một cầu nối trên máy chủ, nên số liệu kết nối là của cầu nối.") } }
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
                if data.flows != nil { whereTo(row, data) }
                if !row.bridged {
                    Section {
                        if let problem = row.snmp?.error, !problem.isEmpty { Label(problem, systemImage: "exclamationmark.triangle") }
                        Button(row.snmp == nil ? "Thiết lập SNMP" : "Sửa SNMP") { editing = true }
                    } footer: { Text("SNMP cho biết tổng lưu lượng camera gửi và nhận. Nhiều camera gia đình không có SNMP.") }
                }
            }
            .navigationTitle(row.name).navigationBarTitleDisplayMode(.inline)
            .refreshable { await reload() }
            .sheet(isPresented: $editing) { SNMPForm(api: api, row: row, done: reload) }
        } else {
            ContentUnavailableView("Camera này không còn nữa.", systemImage: "web.camera")
        }
    }

    /// Where the camera sends to on the internet. Without reports from the router nothing is known, and that is what it says.
    private func whereTo(_ row: Monitor.Row, _ data: Monitor) -> some View {
        Section("Kết nối ra Internet") {
            if (row.destinations ?? []).isEmpty { Text(data.silence(row)).foregroundStyle(Color.muted) }
            ForEach(row.destinations ?? []) { place in
                DisclosureGroup {
                    ForEach(place.top, id: \.ip) { remote in
                        VStack(alignment: .leading) {
                            Text(verbatim: remote.ip).font(.subheadline.monospaced())
                            Text("Gửi \(Monitor.volume(remote.sent)), nhận \(Monitor.volume(remote.received)), lần cuối \(ago(remote.last))").font(.footnote).foregroundStyle(Color.muted)
                        }
                    }
                    if place.addresses > place.top.count { Text("Và \(String(place.addresses - place.top.count)) địa chỉ khác").font(.footnote).foregroundStyle(Color.muted) }
                } label: {
                    VStack(alignment: .leading) {
                        Text(place.name + (place.abroad ? " (\(tr("Nước ngoài")))" : ""))
                        Text("Gửi \(Monitor.volume(place.sent)), nhận \(Monitor.volume(place.received))").font(.subheadline).foregroundStyle(Color.muted)
                    }
                }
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
            .font(.footnote).foregroundStyle(Color.muted).accessibilityHidden(true)
        }
    }

    @ViewBuilder
    private var key: some View {
        Label { Text("Có kết nối") } icon: { Image(systemName: "square.fill").foregroundStyle(.tint) }
        Label { Text("Chập chờn") } icon: { Image(systemName: "square.fill").foregroundStyle(Color.alert) }
        Label { Text("Bị mất") } icon: { Image(systemName: "square.fill").foregroundStyle(Color.primary) }
    }

    @ViewBuilder
    private func chart(_ title: LocalizedStringKey, _ points: [Monitor.Point], _ data: Monitor, _ series: [(String, KeyPath<Monitor.Point, Double?>)], _ unit: @escaping (Double?) -> String) -> some View {
        let dots = Self.dots(points, series, date)
        if !dots.isEmpty {
            Section(title) {
                Chart(dots) { dot in
                    LineMark(x: .value("Lúc", dot.at), y: .value("", dot.value), series: .value("", dot.run)).foregroundStyle(by: .value("", dot.series)).lineStyle(by: .value("", dot.series))
                }
                .chartXScale(domain: date(data.from) ... date(data.until))
                .chartYScale(domain: 0 ... max(1, dots.map(\.value).max() ?? 1))
                .chartYAxis { AxisMarks(values: .automatic(desiredCount: 3)) { mark in AxisGridLine(); AxisValueLabel { Text(unit(mark.as(Double.self))) } } }
                .chartForegroundStyleScale(domain: series.map(\.0), range: [session.accent, Color.primary].prefix(series.count).map(\.self))
                .chartLegend(series.count > 1 ? .visible : .hidden)
                .frame(height: 170)
                Text("Cao nhất \(unit(dots.map(\.value).max()))").font(.footnote).foregroundStyle(Color.muted)
            }
        }
    }

    private static func dots(_ points: [Monitor.Point], _ series: [(String, KeyPath<Monitor.Point, Double?>)], _ date: (Int) -> Date) -> [Dot] {
        var dots: [Dot] = [], run = 0
        for (name, path) in series {
            run += 1
            for point in points {
                if let value = point[keyPath: path] { dots.append(Dot(id: dots.count, run: "\(run)", at: date(point.at), value: value, series: name)) } else { run += 1 }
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
            .confirmationDialog("Tắt SNMP của \(row.name)? Bạn phải nhập lại mật khẩu nếu muốn bật lại.", isPresented: $stopping, titleVisibility: .visible) {
                Button("Tắt SNMP", role: .destructive) { run { try await api.perform("DELETE", "/api/cameras/\(row.id)/snmp") } }
            }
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
