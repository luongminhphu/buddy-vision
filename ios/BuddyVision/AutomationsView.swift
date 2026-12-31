import SwiftUI

// Tự động hoá: when the cameras see something, if it fits, then something is done. The household makes these flows itself.
// The server decides everything; this draws and asks. The same as server/web/automations.js.

nonisolated struct Skip: Codable, Equatable {
    var from, until: Int
    var why = ""
    var by: String? // who asked for it; the server fills it in

    static var midnight: Int { Int(Calendar.current.date(byAdding: .day, value: 1, to: Calendar.current.startOfDay(for: Date()))!.timeIntervalSince1970) } // where today ends
    var isNow: Bool { let now = Int(Date().timeIntervalSince1970); return from <= now && now < until }
    var span: String { until == Self.midnight && from < Self.midnight ? tr("hết hôm nay") : tr("từ \(when(from)) đến \(when(until))") }
    var about: String { [why, (by ?? "").isEmpty ? "" : tr("\(by ?? "") đặt")].filter { !$0.isEmpty }.joined(separator: ", ") }
    var words: String { [span, about].filter { !$0.isEmpty }.joined(separator: ", ") }
}

nonisolated struct Flow: Codable, Identifiable, Equatable {
    nonisolated struct Trigger: Codable, Equatable {
        var kind: String // seen, recognised, stranger, child, arrival, checkin, sensor, weather or time
        var cameras: [String] = []
        var places: [Int] = []
        var sees: [String] = []
        var subjects: [Int] = [] // recognised: empty for anyone with a name; arrival: who usually brings the child
        var sure = false // not the AI's guesses
        var child = 0 // 0 for any
        var alerts: [String] = [] // empty for any
        var at = ""
        var from = ""
        var to = ""
        var days: [Int] = [] // 0 is Sunday, empty for every day
        var around: String? // stranger: indoor or outdoor for every camera there, now and later; else the chosen ones
        var stays: Int? // stranger: minutes they have to be around, 0 tells at once
        var sensors: [Int]?
        var becomes: String? // sensor: ok, low, high or silent; of a yes or no, high is yes; weather: rain, sun or shade
        var spots: [String]? // weather
        var me: String? // seen, recognised: skip or run when only an admin who marked themselves is there
    }
    nonisolated struct Condition: Codable, Equatable, Identifiable {
        var kind: String // hours, gap or ask; each once
        var from = ""
        var to = ""
        var days: [Int] = []
        var minutes = 0
        var text = ""
        var cameraId = "" // ask: where to look when the flow starts by the clock
        var subjects: [Int]? // who: empty for anyone with a name, seen in the last `minutes`
        var not: Bool? // who: not seen
        var here: Bool? // who: by the camera that started the flow
        var id: String { kind }
    }
    nonisolated struct Action: Codable, Equatable, Identifiable {
        var kind: String // notify, screen, switch or webhook
        var text = ""
        var minutes = 0
        var gadget = 0
        var seconds = 0
        var url = "" // only on the way in
        var host = "" // what may be shown of it
        var keep = 0 // which saved address to keep, counted from 1
        var level: Int? // brightness of a light, or how far a curtain opens
        var id = UUID() // only here: the same kind can be there twice

        enum CodingKeys: CodingKey { case kind, text, minutes, gadget, seconds, url, host, keep, level }

        // By hand for `level`: the server keeps the old one when it is left out, and drops it when it is null.
        func encode(to encoder: Encoder) throws {
            var all = encoder.container(keyedBy: CodingKeys.self)
            try all.encode(kind, forKey: .kind)
            try all.encode(text, forKey: .text)
            try all.encode(minutes, forKey: .minutes)
            try all.encode(gadget, forKey: .gadget)
            try all.encode(seconds, forKey: .seconds)
            try all.encode(url, forKey: .url)
            try all.encode(host, forKey: .host)
            try all.encode(keep, forKey: .keep)
            try all.encode(level, forKey: .level)
        }
    }
    var id = 0
    var name = ""
    var enabled = true
    var menu = false // on the first screen
    var when: Trigger?
    var ifs: [Condition] = []
    var thens: [Action] = []
    var problem = "" // why it can't work now
    var lastAt = 0
    var skips: [Skip] = []
    var alone: Bool? // a spoke runs it when it is cut off from the server

    nonisolated struct Run: Codable {
        var at: Int
        var about, failed: String
        var test: Bool
        var late: Bool? // a spoke ran it alone
        var title: String { let words = [test ? tr("Gửi thử") : "", about].filter { !$0.isEmpty }.joined(separator: ": "); return words.isEmpty ? BuddyVision.when(at) : words }
    }
    /// What the cameras of a way home saw in its hours of one day.
    nonisolated struct Day: Codable {
        nonisolated struct Kid: Codable { var id: Int; var name: String }
        nonisolated struct Seen: Codable {
            var cameraId: String
            var events, people, faces, child: Int // child: who was taken for the child
            var groups: [Int] // as in the list of people
            var words: String {
                if events == 0 { return tr("Camera không báo có chuyển động nào. Hãy chọn camera khác nhìn thấy lối vào.") }
                if people == 0 { return tr("\(String(events)) lần có chuyển động, nhưng app không thấy rõ người nào. Có thể người ở quá xa hoặc bị khuất.") }
                if child > 0 { return tr("Thấy \(String(people)) người, có nhận ra bé.") }
                if faces == 0 { return tr("Thấy \(String(people)) người, không rõ mặt ai. Nên chọn thêm camera ngang tầm mặt, gần lối vào.") }
                return tr("Thấy \(String(people)) người, rõ mặt \(String(faces)) người, không nhận ra bé.")
            }
        }
        var from, to: Int
        var children: [Kid]
        var cameras: [Seen]
    }
    /// Where rain or sun is known: a rain reminder, or a place drawn on a camera.
    nonisolated struct Spot: Codable, Identifiable {
        var id, kind, name, cameraId: String // kind: rain or sun
        var enabled: Bool
    }
    nonisolated struct Ready: Codable, Identifiable {
        var id, group, name, about, missing, note, href: String
        var child: Bool? // which child has to be chosen first
        var automation: Flow?
    }
    nonisolated struct Shelf: Codable { var automations: [Flow]; var templates: [Ready]; var ai: Bool; var unwatched: [String]?; var people: Bool?; var sensors: [Nodes.Sensor]?; var spots: [Spot]? }
    nonisolated struct Draft: Codable { var automation: Flow; var notes: [String] }
    nonisolated struct Outcome: Codable { var kind, failed: String }
    nonisolated struct Done: Codable { var done: [Outcome] }
    nonisolated struct Trial: Codable {
        nonisolated struct Time: Codable { var at: Int; var camera, text: String; var event: CameraEvent? }
        var total: Int
        var times: [Time]
        var note: String
        var upcoming: Bool?
    }
    /// A flow with a place on the first screen.
    nonisolated struct Pinned: Codable, Identifiable {
        var id: Int
        var name, kind: String
        var enabled: Bool
        var problem: String
        var skips: [Skip]
        var maySkip: Bool
        var runs: [Run]

        var state: (mark: Mark, text: String) {
            if !problem.isEmpty { return (.bad, problem) }
            if !enabled { return (.quiet, tr("Luồng đang tắt")) }
            if let now = skips.first(where: \.isNow) { return (.quiet, tr("Đang bỏ qua \(now.words)")) }
            return (.good, tr("Đang chạy"))
        }
    }

    // MARK: Words and signs

    static let sees = ["person", "vehicle", "pet", "motion"]
    static let childAlerts = ["child_avoid", "child_stranger", "child_unseen", "child_bedtime"], arrivals = ["home_seen", "home_late"]
    static let whens = ["seen", "recognised", "stranger", "child", "arrival", "sensor", "weather", "checkin", "time"], conditions = ["hours", "gap", "who", "ask"], actions = ["notify", "screen", "switch", "webhook"]
    static let groups = ["child", "family", "cafe", "shop", "warehouse", "school"]
    static let weathers = ["rain", "sun", "shade"]
    static let noAI = ["child", "arrival", "checkin"]

    static func label(_ kind: String) -> String {
        switch kind {
        case "person": tr("Người")
        case "vehicle": tr("Xe")
        case "pet": tr("Vật nuôi")
        case "motion": tr("Chuyển động")
        case "child_avoid": tr("Tới khu vực cần tránh")
        case "child_stranger": tr("Đi cùng người lạ")
        case "child_unseen": tr("Lâu không thấy")
        case "child_bedtime": tr("Rời phòng trong giờ ngủ")
        case "home_seen": tr("Thấy bé về, kèm ai đi cùng")
        case "home_late": tr("Hết giờ mà chưa thấy bé, hoặc không biết")
        case "seen": tr("Camera thấy")
        case "recognised": tr("Nhận ra ai, cái gì")
        case "stranger": tr("Thấy người chưa quen")
        case "child": tr("An toàn cho bé báo")
        case "arrival": tr("Bé đi học về")
        case "sensor": tr("Cảm biến báo")
        case "weather": tr("Nắng mưa")
        case "rain": tr("Có vẻ mưa mà đồ còn phơi")
        case "sun": tr("Bắt đầu có nắng")
        case "shade": tr("Hết nắng")
        case "checkin": tr("Khách quen tới quầy")
        case "time": tr("Tới giờ")
        case "hours": tr("Trong khung giờ")
        case "gap": tr("Không lặp lại")
        case "who": tr("Ai vừa được thấy")
        case "ask": tr("AI nhìn và trả lời có")
        case "notify": tr("Gửi cảnh báo")
        case "screen": tr("Hiện lên màn hình quầy")
        case "switch": tr("Điều khiển thiết bị")
        default: tr("Gửi sang phần mềm khác")
        }
    }
    static func symbol(_ kind: String) -> String {
        ["seen": "web.camera", "recognised": "person.fill.checkmark", "stranger": "person.fill.questionmark", "who": "person.2", "child": "figure.child", "arrival": "house", "sensor": "waveform.path.ecg", "weather": "cloud.rain", "checkin": "cup.and.saucer", "time": "calendar.badge.clock", "hours": "clock", "gap": "timer", "ask": "sparkles",
         "notify": "bell", "screen": "display", "switch": "lightbulb"][kind] ?? "point.3.connected.trianglepath.dotted"
    }
    static func group(_ id: String) -> String {
        switch id {
        case "child": tr("An toàn cho bé")
        case "cafe": tr("Quán cà phê")
        case "shop": tr("Cửa hàng")
        case "warehouse": tr("Kho")
        case "school": tr("Trường học")
        default: tr("Gia đình")
        }
    }
    static func day(_ day: Int) -> String { [tr("CN"), tr("T2"), tr("T3"), tr("T4"), tr("T5"), tr("T6"), tr("T7")][day % 7] }
    static let week = [1, 2, 3, 4, 5, 6, 0]
    static func around(_ side: String) -> String { side == "indoor" ? tr("Mọi camera trong nhà") : tr("Mọi camera ngoài trời") }
    static func on(_ days: [Int]) -> String { days.isEmpty || days.count == 7 ? "" : tr(", \(week.filter(days.contains).map(day).joined(separator: " "))") }

    /// What a message can hold. The server knows the short names, people see words in their language.
    static var fills: [(key: String, word: String, label: String)] { [("{name}", tr("{tên}"), tr("Tên")), ("{note}", tr("{ghi chú}"), tr("Ghi chú")), ("{camera}", tr("{camera}"), "Camera"), ("{time}", tr("{giờ}"), tr("Giờ"))] }
    static func shown(_ text: String) -> String { fills.reduce(text) { $0.replacingOccurrences(of: $1.key, with: $1.word) } }
    static func sent(_ text: String) -> String { fills.reduce(text) { $0.replacingOccurrences(of: $1.word, with: $1.key) } }
}

/// What the household has, to choose from and to name.
struct Household {
    var cameras: [Camera] = []
    var places: [Place] = []
    var subjects: [Subject] = []
    var children: [Child] = []
    var gadgets: [Gadget] = []
    var able: [Able] = []
    var sensors: [Nodes.Sensor] = [] // of every place
    var spots: [Flow.Spot] = []
    var unwatched: [String] = [] // cameras where nobody is looked for
    var recognises = true // whether the server looks for people at all
    var user: Int? // who looks at it

    static func load(_ api: API, _ session: Session) async throws -> Household {
        var home = Household()
        home.user = session.user?.id
        home.cameras = session.layout.sorted(try await api.get("/api/cameras"))
        home.places = try await api.get("/api/places")
        home.subjects = try await api.get("/api/subjects")
        let kids: Children = try await api.get("/api/children")
        home.children = kids.children
        home.gadgets = try await api.get("/api/gadgets")
        home.able = (try? await api.get("/api/capabilities")) ?? [] // only for the marks
        return home
    }

    func called(_ one: Subject) -> String { one.adminId != nil && one.adminId == user ? tr("\(one.name) (Tôi)") : one.name }
    private func called(_ id: Int) -> String { subjects.first { $0.id == id }.map(called) ?? tr("tên đã xoá") }
    private func names(_ list: [String]) -> String { list.count > 2 ? tr("\(list.prefix(2).joined(separator: ", ")) và \(String(list.count - 2)) nơi khác") : list.joined(separator: ", ") }
    func place(_ when: Flow.Trigger) -> String {
        names(when.places.map { id in places.first { $0.id == id }?.name ?? tr("khu vực đã xoá") } + when.cameras.map { id in cameras.first { $0.id == id }?.name ?? id })
    }

    private func who(_ one: Flow.Condition) -> String {
        let list = one.subjects ?? [], names = list.isEmpty ? tr("ai trong nhà") : list.map { called($0) }.joined(separator: ", ")
        return one.not == true ? tr("\(length(one.minutes * 60)) qua không thấy \(names)") : one.here == true ? tr("\(length(one.minutes * 60)) qua có thấy \(names) ở cùng camera") : tr("\(length(one.minutes * 60)) qua có thấy \(names)")
    }

    private func words(_ when: Flow.Trigger) -> String {
        let place = place(when)
        switch when.kind {
        case "seen": return tr("Camera thấy \(when.sees.map { Flow.label($0).lowercased() }.joined(separator: ", ")) ở \(place.isEmpty ? "..." : place)\(when.me == "run" ? tr(", kể cả khi chỉ có Tôi") : "")")
        case "recognised":
            let who = when.subjects.isEmpty ? tr("bất kỳ ai đã đặt tên") : when.subjects.map { called($0) }.joined(separator: ", ")
            return tr("Nhận ra \(who)\(when.me == "skip" ? tr(" trừ Tôi") : "")\(place.isEmpty ? "" : tr(" ở \(place)"))")
        case "stranger":
            let around = when.around.flatMap { $0.isEmpty ? nil : Flow.around($0).lowercased() }
            return tr("Thấy người app không nhận ra") + [around, place.isEmpty ? nil : place].compactMap { $0.map { tr(" ở \($0)") } }.joined() + ((when.stays ?? 0) > 0 ? tr(", quanh quẩn từ \(length((when.stays ?? 0) * 60))") : "")
        case "child": return tr("An toàn cho bé báo: \((when.alerts.isEmpty ? Flow.childAlerts : when.alerts).map { Flow.label($0).lowercased() }.joined(separator: ", "))")
        case "arrival": return tr("Chờ \(subjects.first { $0.id == when.child }?.name ?? children.first { $0.id == when.child }?.name ?? tr("bé")) về từ \(when.from) đến \(when.to)\(Flow.on(when.days))")
        case "checkin": return place.isEmpty ? tr("Khách quen tới quầy") : tr("Khách quen tới quầy, nhận khuôn mặt ở \(place)")
        case "sensor":
            let chosen = sensors.filter { when.sensors?.contains($0.id) == true }
            return "\(chosen.isEmpty ? "..." : names(chosen.map(\.name))) \(chosen.turns.first { $0.state == when.becomes }?.words ?? "...")"
        case "weather": return tr("\(Flow.label(when.becomes ?? "rain")) ở \(when.spots?.isEmpty != false ? "..." : names((when.spots ?? []).map { id in spots.first { $0.id == id }?.name ?? tr("chỗ đã xoá") }))")
        default: return tr("Tới \(when.at)\(Flow.on(when.days))")
        }
    }

    private func switching(_ one: Flow.Action) -> String {
        let gadget = gadgets.first { $0.id == one.gadget }, name = gadget?.name ?? "..."
        if gadget?.kind == "curtain" {
            let level = one.level ?? 100
            return level == 0 ? tr("đóng \(name)") : level == 100 ? tr("mở \(name)") : tr("mở \(name) \("\(level)%")")
        }
        if let level = one.level, level > 0 { return tr("bật \(name), độ sáng \("\(level)%")") }
        return tr("bật \(name)")
    }

    func sentence(_ flow: Flow) -> String {
        let ifs = flow.ifs.map { one in
            one.kind == "hours" ? tr("từ \(one.from) đến \(one.to)\(Flow.on(one.days))") : one.kind == "gap" ? tr("cách nhau ít nhất \(length(one.minutes * 60))") : one.kind == "who" ? who(one) : tr("AI thấy đúng: \(one.text)")
        }
        let thens = flow.thens.map { one in
            switch one.kind {
            case "notify": tr("gửi cảnh báo")
            case "screen": tr("hiện lên màn hình quầy")
            case "switch": switching(one)
            default: tr("gửi tới \(one.host.isEmpty ? tr("phần mềm khác") : one.host)")
            }
        }
        return ((flow.when.map { [words($0)] } ?? []) + ifs).joined(separator: ", ") + ". " + tr("Thì \(thens.joined(separator: ", ")).")
    }
}

/// What each camera can do, as far as the server knows.
nonisolated struct Able: Codable {
    nonisolated struct Can: Codable {
        var id, label, has: String // has: yes, no or unknown
        var on: Bool?
        var fit: Fit { has == "no" ? .no : has != "yes" ? .unknown : on == false && !["light", "siren"].contains(id) ? .off : .good } // a lamp that is off is only waiting
    }
    var cameraId: String
    var readAt: Int // 0: nobody asked the camera yet
    var can: [Can]
}

/// How well a camera fits what a flow looks for, the best first.
nonisolated enum Fit: Int, CaseIterable {
    case good, off, no, unknown // unknown: nobody can tell yet

    var label: String { switch self { case .good: tr("Dùng được"); case .off: tr("Cần bật thêm"); case .no: tr("Không hỗ trợ"); case .unknown: tr("Chưa rõ") } }
    var symbol: String { ["checkmark", "exclamationmark.triangle", "xmark", "questionmark.circle"][rawValue] }
}

private struct FitMark: View {
    var fit: Fit
    var text: String?
    var body: some View {
        Label { Text(text ?? fit.label) } icon: { Image(systemName: fit.symbol).foregroundStyle(fit == .good ? AnyShapeStyle(.tint) : fit == .off ? AnyShapeStyle(Color.alert) : AnyShapeStyle(Color.muted)) }
            .font(.subheadline).foregroundStyle(Color.muted)
    }
}

extension Household {
    /// What sensors of one sort can tell. A limit that none of them has never tells, unless the flow already waits for it.
    func turns(_ these: [Nodes.Sensor], _ kept: String?) -> [(state: String, words: String)] {
        these.turns.filter { one in one.state == kept || (one.state != "low" || these.contains { $0.low != nil }) && (one.state != "high" || these.contains { $0.yesNo || $0.high != nil }) }
    }

    /// Starts a flow anew with another sort of sensor.
    func choose(_ sort: String, _ when: inout Flow.Trigger) {
        let these = sensors.filter { $0.sort == sort }
        (when.sensors, when.becomes) = (these.count == 1 ? these.map(\.id) : [], turns(these, nil).first?.state ?? "high")
    }

    /// The places where that can be told.
    func spots(_ becomes: String?) -> [Flow.Spot] { spots.filter { ($0.kind == "rain") == (becomes == "rain") } }

    /// Starts a flow anew with other weather. The same places stay for sun and shade.
    func choose(weather: String, _ when: inout Flow.Trigger) {
        let these = spots(weather).map(\.id), kept = (when.spots ?? []).filter(these.contains)
        (when.becomes, when.spots) = (weather, these.count == 1 ? these : kept)
    }

    /// The abilities that make a camera tell of this. The server counts line crossing, zones and faces as a person too.
    private static let tells = ["person": ["person", "line", "area", "face"], "vehicle": ["vehicle"], "motion": ["motion"]]

    /// As well as the worst of all that a flow looks for. The label is what has to be turned on.
    func suits(_ camera: String, _ sees: [String]) -> (fit: Fit, label: String) {
        let can = able.first { $0.cameraId == camera }?.can ?? []
        return sees.map { see -> (fit: Fit, label: String) in
            let found = (Self.tells[see] ?? []).compactMap { id in can.first { $0.id == id } }
            for fit in [Fit.good, .off] { if let one = found.first(where: { $0.fit == fit }) { return (fit, one.label) } }
            return (found.first?.has == "no" ? .no : .unknown, "")
        }.max { $0.fit.rawValue < $1.fit.rawValue } ?? (.unknown, "")
    }

    fileprivate func mark(_ camera: String, _ sees: [String]) -> FitMark? {
        if able.isEmpty || sees.isEmpty { return nil }
        let one = suits(camera, sees)
        return FitMark(fit: one.fit, text: one.fit == .off ? tr("Cần bật \(one.label)") : nil)
    }

    fileprivate func mark(_ place: Int, _ sees: [String]) -> FitMark? {
        if able.isEmpty || sees.isEmpty { return nil }
        let inside = places.inside(place), fits = cameras.filter { inside.contains($0.placeId ?? 0) }.map { suits($0.id, sees).fit }, good = fits.filter { $0 == .good }.count
        if fits.isEmpty { return FitMark(fit: .no, text: tr("Chưa có camera")) }
        return good > 0 ? FitMark(fit: .good, text: tr("Dùng được \(String(good))/\(String(fits.count)) camera")) : FitMark(fit: fits.contains(.off) ? .off : fits.allSatisfy { $0 == .no } ? .no : .unknown)
    }

    /// On a ready-made flow: the cameras it would work with.
    @ViewBuilder
    fileprivate func reach(_ when: Flow.Trigger?) -> some View {
        if let when, when.kind == "seen", !able.isEmpty {
            let of = { (fit: Fit) in cameras.filter { suits($0.id, when.sees).fit == fit }.map(\.name).joined(separator: ", ") }
            let good = of(.good), off = of(.off), unknown = !of(.unknown).isEmpty
            if !good.isEmpty { FitMark(fit: .good, text: tr("Dùng được ở \(good)")) } else if off.isEmpty { FitMark(fit: unknown ? .unknown : .no, text: unknown ? tr("Chưa rõ camera nào hỗ trợ") : tr("Chưa camera nào hỗ trợ")) }
            if !off.isEmpty { FitMark(fit: .off, text: tr("Cần bật thêm ở \(off)")) }
        }
    }
}

/// Every area and camera, with what it can do. Cameras that were never read are read now.
private struct AbilitiesView: View {
    let api: API
    @State var home: Household
    @State private var reading = ""
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section {
                Text("Chưa rõ nghĩa là camera không nói. Tính năng đó vẫn có thể chạy, hãy bấm Chạy thử để biết.").foregroundStyle(Color.muted)
                if !reading.isEmpty { HStack { ProgressView(); Text("Đang đọc camera \(reading)") } }
                if home.cameras.isEmpty { Text("Chưa có camera nào") }
            }
            ForEach(home.places.tree.map(\.0)) { place in
                let here = home.cameras.filter { $0.placeId == place.id }
                if !here.isEmpty || !home.places.contains(where: { $0.parentId == place.id }) { area(place.name, here) }
            }
            let loose = home.cameras.filter { camera in !home.places.contains { $0.id == camera.placeId } }
            if !loose.isEmpty { area(tr("Chưa xếp khu vực"), loose) }
        }
        .navigationTitle("Camera làm được gì").navigationBarTitleDisplayMode(.inline)
        .task { await read() }
        .errorAlert($error)
    }

    private func area(_ name: String, _ cameras: [Camera]) -> some View {
        Section {
            if cameras.isEmpty { Text("Chưa có camera, nên chưa có luồng nào nhìn được ở đây.").foregroundStyle(Color.muted) } else if !cameras.contains(where: { home.suits($0.id, ["person"]).fit == .good }) {
                Label { Text("Chưa có camera nào ở đây chắc chắn báo được khi có người.") } icon: { Image(systemName: "exclamationmark.triangle").foregroundStyle(Color.alert) }.font(.subheadline)
            }
            ForEach(cameras) { camera in
                let can = Dictionary(grouping: home.able.first { $0.cameraId == camera.id }?.can ?? [], by: \.fit)
                VStack(alignment: .leading, spacing: 6) {
                    Text(camera.name).font(.headline)
                    ForEach(Fit.allCases.filter { can[$0] != nil }, id: \.self) { fit in FitMark(fit: fit, text: "\(fit.label): \((can[fit] ?? []).map(\.label).joined(separator: ", "))") }
                }
                if can[.off] != nil { NavigationLink { CameraView(api: api, camera: camera, advanced: true) } label: { Text("Mở để bật").foregroundStyle(.tint) }.accessibilityLabel("Mở Nâng cao của \(camera.name)") }
            }
        } header: { Text(name) }
    }

    private func read() async {
        do {
            home.able = try await api.get("/api/capabilities")
            let new = home.able.filter { $0.readAt == 0 }
            for one in new {
                reading = home.cameras.first { $0.id == one.cameraId }?.name ?? one.cameraId
                _ = try? await api.data("GET", "/api/cameras/\(one.cameraId)/options") // one that is away stays unknown
                if Task.isCancelled { return }
            }
            reading = ""
            if !new.isEmpty { home.able = try await api.get("/api/capabilities") }
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

// MARK: - In the settings

/// Everything for an admin, the way to the counter for an operator.
struct AutomationsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var shelf: Flow.Shelf?
    @State private var home = Household()
    @State private var group = "child"
    @State private var words = ""
    @State private var drafting = false
    @State private var editing: Editing?
    @State private var skipping: Skippable?
    @State private var testing: Flow?
    @State private var tested: [Flow.Outcome]?
    @State private var removing: Flow?
    @State private var past: Flow?
    @State private var error: Error?

    @State private var choosing: Editing? // a template that waits for the child it is about
    @State private var chosen: Editing?
    private struct Editing: Identifiable { var id = UUID(); var flow: Flow; var notes: [String] = []; var child = 0 }

    var body: some View {
        SoftForm {
            if session.role != .admin {
                Section { NavigationLink("Mở Màn hình quầy") { CounterView(api: api) } } footer: { Text("Khách quen tới thì tên và món quen hiện ở đây.") }
            } else if let shelf {
                Section {
                    ForEach(shelf.automations) { row($0) }
                    Button("Tạo luồng", systemImage: "plus") { editing = Editing(flow: Flow()) }
                    NavigationLink("Camera làm được gì") { AbilitiesView(api: api, home: home) }
                    NavigationLink("Màn hình quầy") { CounterView(api: api) }
                } footer: { Text(shelf.automations.isEmpty ? "Chưa có luồng nào. Chọn một mẫu ở dưới, viết bằng lời, hoặc tự ghép từ khối trống." : "Khi camera thấy một điều, nếu đúng lúc, thì app tự làm việc bạn chọn.") }
                Section("Viết bằng lời") {
                    if shelf.ai {
                        TextField("Có người ở cổng sau 22 giờ thì bật đèn sân và báo cả nhà", text: $words, axis: .vertical).lineLimit(2...).accessibilityLabel("Mô tả luồng bằng lời")
                        GoButton(title: "Dựng luồng", busy: drafting) { hideKeyboard(); draft() }.disabled(drafting || words.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    } else {
                        Text("Cần bật dịch vụ AI để viết luồng bằng lời.")
                        NavigationLink("Mở Dịch vụ AI") { SettingsPage(api: api, now: .ai) }
                    }
                }
                Section {
                    Picker("Nhóm mẫu", selection: $group) { ForEach(Flow.groups.filter { id in shelf.templates.contains { $0.group == id } }, id: \.self) { Text(Flow.group($0)).tag($0) } }
                    ForEach(shelf.templates.filter { $0.group == group }) { ready($0) }
                } header: { Text("Mẫu làm sẵn") }
                Section {
                    NavigationLink("Lời nhắc") { SettingsPage(api: api, now: .reminders) }
                } footer: { Text("Nhắc cửa mở quá lâu hay đèn còn sáng nằm ở Lời nhắc.") }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Tự động hoá").navigationBarTitleDisplayMode(.inline).tip(session.role == .admin ? "automations" : "counter")
        .sheet(item: $choosing, onDismiss: {
            guard let next = chosen else { return }
            chosen = nil
            Task { await load(); editing = next } // the name may be new
        }) { one in ChildPicker(api: api, known: home.subjects.filter { $0.kind == "person" && ($0.adminId ?? 0) == 0 }) { chosen = Editing(flow: one.flow.about($0), child: $0) } }
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { FlowForm(api: api, home: home, ai: shelf?.ai == true, flow: $0.flow, notes: $0.notes, child: $0.child) }
        .sheet(item: $skipping, onDismiss: { Task { await load() } }) { SkipView(api: api, flow: $0) }
        .sheet(item: $past) { PastView(api: api, flow: $0) }
        .confirmationDialog("Xoá luồng \"\(removing?.name ?? "")\"?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { flow in
            Button("Xoá", role: .destructive) { run { try await api.perform("DELETE", "/api/automations/\(flow.id)") } }
        } message: { _ in Text("Lịch sử chạy của luồng này cũng bị xoá.") }
        .alert("Gửi thử \"\(testing?.name ?? "")\"?", isPresented: Binding(get: { testing != nil }, set: { if !$0 { testing = nil } }), presenting: testing) { flow in
            Button("Gửi thử") { run { let answer: Flow.Done = try await api.send("POST", "/api/automations/\(flow.id)/run", [String: String]()); tested = answer.done } }
            Button("Huỷ", role: .cancel) {}
        } message: { _ in Text("Các việc trong ô Thì được làm thật một lần với dữ liệu mẫu: cả nhà nhận cảnh báo, đèn hoặc còi bật lên.") }
        .alert("Kết quả gửi thử", isPresented: Binding(get: { tested != nil }, set: { if !$0 { tested = nil } }), presenting: tested) { _ in Button("Đóng", role: .cancel) {} } message: { done in
            Text(verbatim: done.map { "\(Flow.label($0.kind)): \($0.failed.isEmpty ? tr("Đã làm xong") : $0.failed)" }.joined(separator: "\n"))
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func row(_ flow: Flow) -> some View {
        let off = flow.skips.first(where: \.isNow)
        return HStack(alignment: .top) {
            Image(systemName: Flow.symbol(flow.when?.kind ?? "")).foregroundStyle(.tint).frame(width: 32).padding(.top, 2).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(flow.name).font(.headline)
                Text(home.sentence(flow)).font(.subheadline).foregroundStyle(Color.muted)
                Text(!flow.enabled ? tr("Đang tắt") : !flow.problem.isEmpty ? flow.problem : off.map { tr("Đang bỏ qua \($0.words)") } ?? (flow.lastAt > 0 ? tr("Chạy gần nhất \(when(flow.lastAt))") : tr("Chưa chạy lần nào")))
                    .font(.subheadline).foregroundStyle(flow.enabled && !flow.problem.isEmpty ? Color.alertText : Color.muted)
                if flow.alone == true, flow.problem.isEmpty { Label("Đèn, còi vẫn chạy khi mất mạng", systemImage: "wifi.slash").font(.subheadline).foregroundStyle(Color.muted) }
            }
            Spacer()
            Menu {
                Button("Sửa", systemImage: "pencil") { editing = Editing(flow: flow) }
                Button(flow.enabled ? "Tạm tắt" : "Bật lại", systemImage: flow.enabled ? "pause" : "play") {
                    var next = flow
                    next.enabled.toggle()
                    for i in next.thens.indices { next.thens[i].keep = i + 1 } // the addresses that are never shown
                    run { let _: [String: Int] = try await api.send("PUT", "/api/automations/\(flow.id)", next) }
                }
                if flow.enabled { Button("Bỏ qua", systemImage: "calendar.badge.minus") { skipping = Skippable(id: flow.id, name: flow.name, skips: flow.skips) } }
                Button("Gửi thử ngay", systemImage: "paperplane") { testing = flow }
                Button("Lịch sử", systemImage: "clock.arrow.circlepath") { past = flow }
                Button("Xoá", systemImage: "trash", role: .destructive) { removing = flow }
            } label: { Label("Tuỳ chọn cho \(flow.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
        }
    }

    private func ready(_ one: Flow.Ready) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(one.name).font(.headline)
            Text(one.about).font(.subheadline).foregroundStyle(Color.muted)
            if one.missing.isEmpty { home.reach(one.automation?.when) }
            let need = one.missing.isEmpty ? one.note : one.missing
            if !need.isEmpty { Label { Text(need) } icon: { Image(systemName: "exclamationmark.triangle").foregroundStyle(Color.alert) }.font(.subheadline) }
            if let flow = one.automation {
                Button { if one.child == true { choosing = Editing(flow: flow) } else { editing = Editing(flow: flow) } } label: { Text("Dùng mẫu này").frame(minHeight: 30) }.buttonStyle(.bordered).accessibilityLabel("Dùng mẫu \(one.name)")
            } else if let page = Self.pages[one.href] {
                NavigationLink { SettingsPage(api: api, now: page) } label: { Text(one.missing.isEmpty ? "Mở" : "Thiết lập trước").foregroundStyle(.tint) }
            }
        }
        .padding(.vertical, 4)
    }

    /// Where the web's addresses are in this app. A camera is added in its own tab.
    private static let pages: [String: Guide.Page] = ["#/children": .child, "#/settings/children": .children, "#/settings/ai": .ai, "#/settings/gadgets": .gadgets, "#/settings/weather": .weather, "#/events": .known]

    private func draft() {
        drafting = true
        Task {
            defer { drafting = false }
            do {
                let made: Flow.Draft = try await api.send("POST", "/api/automations/draft", ["text": words])
                editing = Editing(flow: made.automation, notes: made.notes)
            } catch { self.error = error }
        }
    }

    private func load() async {
        guard session.role == .admin else { return }
        do {
            home = try await .load(api, session)
            shelf = try await api.get("/api/automations")
            (home.unwatched, home.recognises, home.sensors, home.spots) = (shelf?.unwatched ?? [], shelf?.people != false, shelf?.sensors ?? [], shelf?.spots ?? [])
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }
}

private struct RunRow: View {
    var run: Flow.Run
    var body: some View {
        Label {
            VStack(alignment: .leading) {
                Text(run.title)
                Text(run.late == true ? "\(when(run.at)), \(tr("Gửi bù sau khi mất mạng"))" : when(run.at)).font(.subheadline).foregroundStyle(Color.muted)
                if !run.failed.isEmpty { Text(run.failed).font(.subheadline).foregroundStyle(Color.alertText) }
            }
        } icon: { Image(systemName: run.failed.isEmpty ? "checkmark" : "exclamationmark.triangle").foregroundStyle(run.failed.isEmpty ? AnyShapeStyle(.tint) : AnyShapeStyle(Color.alert)) }
    }
}

private struct PastView: View {
    let api: API
    var flow: Flow
    @Environment(\.dismiss) private var dismiss
    @State private var runs: [Flow.Run]?
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                if let runs {
                    ForEach(runs.indices, id: \.self) { i in
                        RunRow(run: runs[i])
                        if flow.when?.kind == "arrival", !runs[i].test { NavigationLink("Xem app đã thấy gì") { ArrivalDay(api: api, flow: flow, at: runs[i].at) } }
                    }
                    if runs.isEmpty { ContentUnavailableView("Chưa chạy lần nào", systemImage: "clock.arrow.circlepath", description: Text("Mỗi lần luồng chạy được ghi ở đây trong 30 ngày.")) }
                } else { LoadingOrRetry { await load() } }
            }
            .navigationTitle("Lịch sử: \(flow.name)").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .task { await load() }
            .errorAlert($error)
        }
    }

    private func load() async {
        do { runs = try await api.get("/api/automations/\(flow.id)/runs") } catch where !error.isCancellation { self.error = error } catch {}
    }
}

/// Why the app missed a child who came home, and naming them in a picture so that it doesn't next time.
private struct ArrivalDay: View {
    let api: API
    var flow: Flow
    var at: Int
    @State private var day: Flow.Day?
    @State private var people: [People.Group] = []
    @State private var cameras: [Camera] = []
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let day {
                Section("Từ \(flow.when?.from ?? "") đến \(flow.when?.to ?? "")") {
                    ForEach(day.cameras, id: \.cameraId) { one in
                        Label {
                            VStack(alignment: .leading) {
                                Text(name(one.cameraId))
                                Text(one.words).font(.subheadline).foregroundStyle(Color.muted)
                            }
                        } icon: { Image(systemName: one.child > 0 ? "checkmark" : "web.camera").foregroundStyle(.tint) }
                    }
                }
                let kid = day.children.count == 1 ? day.children.first : nil
                Section {
                    ForEach(people) { row($0, kid) }
                    if people.isEmpty { Text("Không còn ảnh người nào trong khung giờ này. Ảnh chỉ được giữ 3 ngày.").foregroundStyle(Color.muted) }
                } header: { Text("Người camera đã thấy") } footer: { if let kid, !people.isEmpty { Text("Thấy \(kid.name) thì bấm Đây là \(kid.name). App nhớ thêm để lần sau nhận ra.") } }
                .disabled(busy)
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle(flow.name).navigationBarTitleDisplayMode(.inline).tip("way-home")
        .task { await load() }
        .errorAlert($error)
    }

    private func row(_ one: People.Group, _ kid: Flow.Day.Kid?) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 12) {
                PersonPicture(api: api, id: one.pictures.first).frame(width: 56, height: 72).clipShape(.rect(cornerRadius: 10))
                VStack(alignment: .leading) {
                    Text(one.name.isEmpty ? tr("Chưa rõ là ai") : one.name).font(.headline)
                    Text(when(one.at)).font(.subheadline).foregroundStyle(Color.muted)
                    Text(one.cameras.map(name).joined(separator: ", ")).font(.subheadline).foregroundStyle(Color.muted)
                }
                .accessibilityElement(children: .combine)
            }
            if let kid, one.subjectId != kid.id {
                Button { mark(one, kid) } label: { Label("Đây là \(kid.name)", systemImage: "checkmark").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered)
            }
        }
    }

    private func name(_ id: String) -> String { cameras.first { $0.id == id }?.name ?? id }

    private func mark(_ one: People.Group, _ kid: Flow.Day.Kid) {
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform("PUT", "/api/people/\(one.id)", ["subjectId": kid.id]) } catch { self.error = error }
            await load()
        }
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            let now: Flow.Day = try await api.get("/api/automations/\(flow.id)/seen?at=\(at)")
            let seen: People = try await api.get("/api/people?from=\(now.from)&to=\(now.to)")
            people = seen.groups.filter { one in !one.pictures.isEmpty && now.cameras.contains { $0.groups.contains(one.id) } }
            day = now
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

// MARK: - The editor

extension Flow {
    /// The same one, about this child.
    func about(_ child: Int) -> Flow {
        var next = self
        if next.when?.kind == "arrival" { next.when?.child = child }
        if next.when?.kind == "recognised" { next.when?.subjects = [child] }
        for i in next.ifs.indices where next.ifs[i].kind == "who" { next.ifs[i].subjects = [child] }
        return next
    }
}

/// Which child a flow is about: anybody with a name, or a new name. An toàn cho bé isn't needed for that.
private struct ChildPicker: View {
    let api: API
    var known: [Subject]
    var pick: (Int) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var adding: Subject?

    var body: some View {
        NavigationStack {
            SoftList {
                Section {
                    ForEach(known) { one in Button { choose(one.id) } label: { Label(one.name, systemImage: "person").frame(maxWidth: .infinity, minHeight: 34, alignment: .leading) } }
                    Button("Thêm tên mới", systemImage: "plus") { adding = Subject(kind: "person", faces: 0) }
                } footer: { Text("Không cần bật An toàn cho bé. App nhận ra bé bằng khuôn mặt, ngay trên máy chủ của bạn.") }
            }
            .navigationTitle("Bé nào?").navigationBarTitleDisplayMode(.inline).tip("child-flows")
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } } }
            .sheet(item: $adding) { SubjectForm(api: api, kinds: ["person"], subject: $0) { choose($0.id) } }
        }
    }

    private func choose(_ id: Int) {
        pick(id)
        dismiss()
    }
}

/// Who of these the app can't recognise yet, with the way to change that right here.
private struct Faceless: View {
    let api: API
    var home: Household
    var ids: [Int]
    var face: (Subject) -> Void

    var body: some View {
        let all = ids.compactMap { id in home.subjects.first { $0.id == id } }.filter { $0.kind == "person" && !$0.auto }
        if !all.isEmpty, !home.recognises {
            warning(tr("Tự nhận ra người đang tắt."))
            NavigationLink("Mở Nhận diện") { KnownView(api: api) }
        } else {
            ForEach(all.filter { $0.faces == 0 }) { one in
                VStack(alignment: .leading, spacing: 8) {
                    warning(tr("App chưa nhớ khuôn mặt của \(one.name), nên chưa tự nhận ra."))
                    Button("Nhớ khuôn mặt", systemImage: "faceid") { face(one) }.buttonStyle(.bordered).accessibilityLabel("Nhớ khuôn mặt của \(one.name)")
                }
            }
        }
    }

    private func warning(_ text: String) -> some View {
        Label { Text(text) } icon: { Image(systemName: "exclamationmark.triangle") }.font(.subheadline).foregroundStyle(Color.alertText)
    }
}

private struct FlowForm: View {
    let api: API
    @State var home: Household
    var ai: Bool
    @State var flow: Flow
    var notes: [String]
    var child: Int // whom it was just chosen for
    @Environment(\.dismiss) private var dismiss
    @State private var original: Flow?
    @State private var facing: Subject?
    @State private var naming: Subject?
    @State private var trial: Flow.Trial?
    @State private var busy = false
    @State private var trying = false
    @State private var error: Error?

    var body: some View {
        let new = flow.id == 0
        NavigationStack {
            SoftForm {
                if !notes.isEmpty {
                    Section {
                        Text("AI đã dựng bản nháp này. Hãy xem lại trước khi lưu.").bold()
                        ForEach(notes, id: \.self) { Text($0) }
                    }
                }
                Section {
                    TextField("Có người ngoài cổng ban đêm", text: $flow.name).accessibilityLabel("Tên luồng")
                    Toggle("Hiện ở trang Nhà", isOn: $flow.menu)
                } header: { Text("Tên luồng") }
                Section {
                    if let now = flow.when {
                        let when = Binding(get: { flow.when ?? now }, set: { if flow.when != nil { flow.when = $0 } }) // Binding($flow.when) crashes when a row asks once more after it was removed
                        title(now.kind) { flow.when = nil }
                        TriggerRows(api: api, home: home, when: when, face: { facing = $0 }, name: { naming = Subject(kind: "person", faces: 0) })
                    } else {
                        add("Chọn khối Khi", Flow.whens.filter { $0 != "child" || !home.children.isEmpty }) { kind in start(kind) }
                    }
                } header: { Text("Khi") } footer: { if flow.when == nil { Text("Chọn một việc làm luồng bắt đầu.") } }
                Section {
                    if arrival { Text("Không cần. Bé đi học về đã có khung giờ và ngày riêng.").foregroundStyle(Color.muted) } else {
                        ForEach($flow.ifs) { one in
                            title(one.wrappedValue.kind) { flow.ifs.removeAll { $0.kind == one.wrappedValue.kind } }
                            condition(one)
                        }
                        let left = Flow.conditions.filter { kind in !flow.ifs.contains { $0.kind == kind } && !(kind == "ask" && Flow.noAI.contains(flow.when?.kind ?? "")) }
                        if !left.isEmpty { add("Thêm điều kiện", left) { flow.ifs.append(Self.condition($0, home)) } }
                    }
                } header: { Text("Nếu") } footer: { if !arrival { Text("Không bắt buộc. Có nhiều điều kiện thì phải đúng tất cả.") } }
                Section {
                    ForEach($flow.thens) { one in
                        title(one.wrappedValue.kind) { flow.thens.removeAll { $0.id == one.wrappedValue.id } }
                        action(one)
                    }
                    add("Thêm việc cần làm", Flow.actions) { flow.thens.append(action(for: $0)) }
                } header: { Text("Thì") } footer: { if flow.thens.isEmpty { Text("Chọn ít nhất một việc cần làm.") } }
                Section {
                    Button { tryOut() } label: { if trying { ProgressView().frame(maxWidth: .infinity) } else { Label("Chạy thử trên 7 ngày qua", systemImage: "testtube.2") } }.disabled(trying || !whole)
                    if let trial { TrialRows(api: api, trial: trial) }
                }
                Section {
                    GoButton(title: new ? "Lưu và bật" : "Lưu", busy: busy) { save(new) }.disabled(busy || !whole || flow.name.trimmingCharacters(in: .whitespaces).isEmpty)
                } footer: {
                    if flow.when == nil { Text("Hãy thêm một khối vào ô Khi.") } else if flow.thens.isEmpty { Text("Hãy thêm ít nhất một việc vào ô Thì.") } else if flow.name.trimmingCharacters(in: .whitespaces).isEmpty { Text("Hãy đặt tên cho luồng ở trên.") }
                }
            }
            .navigationTitle(new ? tr("Luồng mới") : tr("Sửa \(original?.name ?? flow.name)")).navigationBarTitleDisplayMode(.inline).tip(arrival ? "way-home" : "automations")
            .cancels(original != nil && flow != original, busy: busy)
            .onChange(of: flow) { trial = nil } // an old trial says nothing about the new flow
            .sheet(item: $facing) { HouseholdFace(api: api, subject: $0, kid: [child, flow.when?.child].contains($0.id)) { await names() } }
            .sheet(item: $naming) { SubjectForm(api: api, kinds: ["person"], subject: $0) { saved in
                await names()
                flow.when?.child = saved.id
            } }
            .errorAlert($error)
        }
        .onAppear {
            guard original == nil else { return }
            for i in flow.thens.indices {
                flow.thens[i].keep = flow.id == 0 ? 0 : i + 1 // which saved address belongs to it, also after another was taken away
                // What is shown is what is saved, also where the device is gone and the first one stands in.
                if flow.thens[i].kind == "switch", let gadget = usable.first(where: { $0.id == flow.thens[i].gadget }) ?? usable.first { fit(&flow.thens[i], to: gadget) }
            }
            original = flow
        }
    }

    private func names() async { home.subjects = (try? await api.get("/api/subjects")) ?? home.subjects }
    private var arrival: Bool { flow.when?.kind == "arrival" }
    private var whole: Bool { flow.when != nil && !flow.thens.isEmpty }

    private func title(_ kind: String, remove: @escaping () -> Void) -> some View {
        HStack {
            Label(Flow.label(kind), systemImage: Flow.symbol(kind)).font(.headline)
            Spacer()
            Button(action: remove) { Label("Bỏ \(Flow.label(kind))", systemImage: "xmark").labelStyle(.iconOnly).frame(width: 44, height: 44) }.buttonStyle(.plain).foregroundStyle(Color.muted)
        }
    }

    private func add(_ title: LocalizedStringKey, _ kinds: [String], _ put: @escaping (String) -> Void) -> some View {
        Menu { ForEach(kinds, id: \.self) { kind in Button(Flow.label(kind), systemImage: Flow.symbol(kind)) { put(kind) } } } label: { Label(title, systemImage: "plus").frame(maxWidth: .infinity, minHeight: 30, alignment: .leading) }
    }

    private func start(_ kind: String) {
        var when = Flow.Trigger(kind: kind)
        if kind == "seen" { when.sees = ["person"] }
        if ["seen", "recognised", "stranger", "arrival"].contains(kind), home.cameras.count == 1 { when.cameras = home.cameras.map(\.id) }
        if kind == "arrival" { (when.from, when.to, when.days, flow.ifs) = ("15:30", "17:30", [1, 2, 3, 4, 5], []) }
        if kind == "time" { when.at = "08:00" }
        if kind == "sensor" { home.choose(home.sensors.first?.sort ?? "", &when) }
        if kind == "weather" { home.choose(weather: "rain", &when) }
        if kind == "stranger" { (when.sure, when.around, when.stays) = (true, "", 0) }
        if Flow.noAI.contains(kind) { flow.ifs.removeAll { $0.kind == "ask" } }
        flow.when = when
    }

    private static func condition(_ kind: String, _ home: Household) -> Flow.Condition {
        kind == "hours" ? .init(kind: kind, from: "22:00", to: "06:00") : kind == "gap" ? .init(kind: kind, minutes: 10) : kind == "who" ? .init(kind: kind, minutes: 30, subjects: [], not: false, here: false) : .init(kind: kind, cameraId: home.cameras.first?.id ?? "")
    }

    private var usable: [Gadget] { home.gadgets.filter { ["light", "siren", "curtain"].contains($0.kind) } } // no flow ever opens a lock

    /// What goes with the device of an action: a level only for a light or a curtain, and a length it can take.
    private func fit(_ one: inout Flow.Action, to gadget: Gadget) {
        if gadget.id != one.gadget { (one.gadget, one.level) = (gadget.id, nil) }
        if gadget.kind == "curtain" { one.level = one.level ?? 100; return }
        if gadget.kind != "light" { one.level = nil }
        if one.seconds == 0 || gadget.kind == "siren" && one.seconds > 300 { one.seconds = gadget.kind == "siren" ? 60 : 300 }
    }

    private func action(for kind: String) -> Flow.Action {
        switch kind {
        case "notify": .init(kind: kind, text: arrival ? "{note}" : "")
        case "screen": .init(kind: kind, minutes: 10)
        case "switch": switchAction()
        default: .init(kind: kind)
        }
    }

    private func switchAction() -> Flow.Action {
        let first = usable.first { $0.kind == "light" } ?? usable.first
        return .init(kind: "switch", gadget: first?.id ?? 0, seconds: first?.kind == "siren" ? 60 : 300, level: first?.kind == "curtain" ? 100 : nil)
    }

    @ViewBuilder
    private func condition(_ one: Binding<Flow.Condition>) -> some View {
        switch one.wrappedValue.kind {
        case "hours":
            Hours(from: one.from, to: one.to)
            Days(days: one.days)
        case "gap":
            Lengths(title: "Nghỉ giữa hai lần chạy", value: one.minutes, choices: [1, 2, 5, 10, 30, 60, 240], unit: 60)
            Text("Tính riêng cho từng người, từng khách.").font(.subheadline).foregroundStyle(Color.muted)
        case "who":
            Picker("Trong nhà", selection: Binding(get: { one.wrappedValue.not == true }, set: { one.wrappedValue.not = $0 })) {
                Text("Vừa thấy người trong số này").tag(false)
                Text("Không thấy ai trong số này").tag(true)
            }
            Several(title: "Ai", none: tr("Bất kỳ ai đã đặt tên"), items: home.subjects.filter { $0.kind == "person" }.map { ($0.id, home.called($0), 0) }, chosen: Binding(get: { one.wrappedValue.subjects ?? [] }, set: { one.wrappedValue.subjects = $0 }))
            Faceless(api: api, home: home, ids: (one.wrappedValue.subjects ?? []).filter { id in !home.children.contains { $0.id == id && $0.enabled } }) { facing = $0 }
            if one.wrappedValue.not != true, ["seen", "recognised", "stranger"].contains(flow.when?.kind ?? "") {
                Picker("Thấy ở đâu", selection: Binding(get: { one.wrappedValue.here == true }, set: { one.wrappedValue.here = $0 })) {
                    Text("Camera nào cũng được").tag(false)
                    Text("Cùng camera với ô Khi").tag(true)
                }
            }
            Lengths(title: "Trong khoảng", value: one.minutes, choices: [2, 5, 10, 30, 60, 240, 480], unit: 60)
            if one.wrappedValue.not == true { Text("Không thấy chưa chắc là vắng nhà: có thể họ ở chỗ không có camera. Có camera đang che riêng tư thì app coi là không biết và không chạy luồng.").font(.subheadline).foregroundStyle(Color.muted) }
        default:
            if ["time", "sensor"].contains(flow.when?.kind) { Picker("Nhìn từ camera", selection: one.cameraId) { ForEach(home.cameras) { Text($0.name).tag($0.id) } } }
            VStack(alignment: .leading) {
                Text("Câu hỏi có hoặc không").font(.subheadline)
                TextField("Có hơn ba người đang đứng chờ không?", text: one.text, axis: .vertical)
            }
            Text(ai ? "Ảnh hiện tại được gửi tới dịch vụ AI, nhiều nhất 3 phút một lần. AI có thể nhầm." : "AI đang tắt trên máy chủ.").font(.subheadline).foregroundStyle(Color.muted)
        }
    }

    @ViewBuilder
    private func action(_ one: Binding<Flow.Action>) -> some View {
        switch one.wrappedValue.kind {
        case "notify": message(one, "Có người ở {camera} lúc {giờ}")
        case "screen":
            message(one, "{tên}: {ghi chú}")
            Lengths(title: "Giữ trên màn hình", value: one.minutes, choices: [2, 5, 10, 30, 60], unit: 60)
        case "switch":
            if let gadget = usable.first(where: { $0.id == one.wrappedValue.gadget }) ?? usable.first {
                Picker("Thiết bị", selection: Binding(get: { gadget.id }, set: { id in
                    if let gadget = usable.first(where: { $0.id == id }) { fit(&one.wrappedValue, to: gadget) }
                })) { ForEach(usable) { Text($0.name).tag($0.id) } }
                if gadget.kind == "curtain" { opening(one) } else { lasting(one, gadget) }
            } else {
                Text("Chưa có đèn, còi hay rèm nào nối với app.")
                NavigationLink("Tìm thiết bị") { SettingsPage(api: api, now: .gadgets) }
            }
        default:
            VStack(alignment: .leading) {
                Text("Địa chỉ webhook").font(.subheadline)
                TextField(one.wrappedValue.host.isEmpty ? "https://" : tr("Đang dùng \(one.wrappedValue.host). Dán vào đây để đổi"), text: one.url).keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
            }
            Text("Dán địa chỉ https của phần mềm nhận, như máy bán hàng, Zapier hay Make. Địa chỉ được mã hoá và không hiện lại.").font(.subheadline).foregroundStyle(Color.muted)
        }
    }

    private func opening(_ one: Binding<Flow.Action>) -> some View {
        let now = one.wrappedValue.level ?? 100
        return Picker("Làm gì", selection: Binding(get: { now }, set: { one.wrappedValue.level = $0 })) {
            ForEach(Set([100, 75, 50, 25, 0, now]).sorted(by: >), id: \.self) { level in
                Text(level == 100 ? tr("Mở hết") : level == 0 ? tr("Đóng") : tr("Mở \("\(level)%")")).tag(level)
            }
        }
    }

    @ViewBuilder
    private func lasting(_ one: Binding<Flow.Action>, _ gadget: Gadget) -> some View {
        Lengths(title: "Rồi tắt sau", value: one.seconds, choices: [30, 60, 300] + (gadget.kind == "siren" ? [] : [900, 3600]), unit: 1)
        if gadget.kind == "light", gadget.dims == true || one.wrappedValue.level != nil {
            let levels = Set([25, 50, 75, 100] + [one.wrappedValue.level].compactMap { $0 }).sorted()
            Picker("Độ sáng", selection: one.level) {
                Text("Như lần trước").tag(Int?.none)
                ForEach(levels, id: \.self) { Text(verbatim: "\($0)%").tag(Int?.some($0)) }
            }
        }
    }

    @ViewBuilder
    private func message(_ one: Binding<Flow.Action>, _ hint: LocalizedStringKey) -> some View {
        VStack(alignment: .leading) {
            Text("Lời nhắn").font(.subheadline)
            TextField(hint, text: Binding(get: { Flow.shown(one.wrappedValue.text) }, set: { one.wrappedValue.text = Flow.sent($0) }), axis: .vertical)
        }
        let named = (["recognised", "sensor"] + Flow.noAI).contains(flow.when?.kind ?? "")
        Menu {
            ForEach(Flow.fills.filter { named || !["{name}", "{note}"].contains($0.key) || $0.key == "{name}" && flow.when?.kind == "weather" }, id: \.key) { fill in Button(fill.label) { one.wrappedValue.text += (one.wrappedValue.text.isEmpty || one.wrappedValue.text.hasSuffix(" ") ? "" : " ") + fill.key } }
        } label: { Label("Chèn vào lời nhắn", systemImage: "plus") }
        if flow.when?.kind == "sensor" { Text("Tên là tên cảm biến. Ghi chú là số đo, nếu cảm biến đo bằng số.").font(.subheadline).foregroundStyle(Color.muted) }
        if arrival { Text("Ghi chú là cả bản tin: bé đã về cùng ai, chưa thấy bé về, hoặc app không biết.").font(.subheadline).foregroundStyle(Color.muted) }
    }

    private func tryOut() {
        trying = true
        Task {
            defer { trying = false }
            do { trial = try await api.send("POST", "/api/automations/try", flow) } catch { self.error = error }
        }
    }

    private func save(_ new: Bool) {
        busy = true
        Task {
            defer { busy = false }
            do {
                let _: [String: Int] = try await api.send(new ? "POST" : "PUT", new ? "/api/automations" : "/api/automations/\(flow.id)", flow)
                dismiss()
            } catch { self.error = error }
        }
    }
}

private struct Hours: View {
    @Binding var from: String
    @Binding var to: String
    var body: some View {
        DatePicker("Từ", selection: wallTime($from), displayedComponents: .hourAndMinute)
        DatePicker("Đến", selection: wallTime($to), displayedComponents: .hourAndMinute)
    }
}

private struct Lengths: View {
    var title: LocalizedStringKey
    @Binding var value: Int
    var choices: [Int]
    var unit: Int // seconds
    var body: some View { Picker(title, selection: $value) { ForEach(Set(choices + [value]).sorted(), id: \.self) { Text(length($0 * unit)).tag($0) } } }
}

private struct Days: View {
    @Binding var days: [Int]

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Ngày, để trống là mọi ngày").font(.subheadline)
            HStack(spacing: 4) {
                ForEach(Flow.week, id: \.self) { day in
                    let on = days.contains(day)
                    Button { if on { days.removeAll { $0 == day } } else { days.append(day) } } label: {
                        Text(Flow.day(day)).font(.subheadline.weight(.medium)).lineLimit(1).minimumScaleFactor(0.6).frame(maxWidth: .infinity, minHeight: 44)
                            .foregroundStyle(on ? AnyShapeStyle(Color.onAccent) : AnyShapeStyle(.primary))
                            .background(on ? AnyShapeStyle(.tint) : AnyShapeStyle(Color(.tertiarySystemFill)), in: .rect(cornerRadius: 10))
                    }
                    .buttonStyle(.plain).accessibilityAddTraits(on ? .isSelected : [])
                }
            }
        }
    }
}

/// Several things of one list, on a page of their own.
private struct Several<ID: Hashable>: View {
    var title: LocalizedStringKey
    var none: String // what an empty choice means
    var items: [(id: ID, name: String, depth: Int)]
    @Binding var chosen: [ID]
    var mark: (ID) -> FitMark? = { _ in nil }

    var body: some View {
        NavigationLink {
            SoftList {
                ForEach(items, id: \.id) { item in
                    Toggle(isOn: Binding(get: { chosen.contains(item.id) }, set: { on in if on { chosen.append(item.id) } else { chosen.removeAll { $0 == item.id } } })) {
                        VStack(alignment: .leading) { Text(item.name); mark(item.id) }
                    }.padding(.leading, CGFloat(item.depth) * 20)
                }
            }
            .navigationTitle(title).navigationBarTitleDisplayMode(.inline)
        } label: {
            LabeledContent(title) { Text(chosen.isEmpty ? none : items.filter { chosen.contains($0.id) }.map(\.name).joined(separator: ", ")).lineLimit(2) }
        }
    }
}

private struct TriggerRows: View {
    let api: API
    var home: Household
    @Binding var when: Flow.Trigger
    var face: (Subject) -> Void
    var name: () -> Void
    @State private var sort: String? // of the sensors to choose from

    var body: some View {
        switch when.kind {
        case "seen":
            Several(title: "Thấy gì", none: tr("Chưa chọn"), items: Flow.sees.map { ($0, Flow.label($0), 0) }, chosen: $when.sees)
            places(tr("Chưa chọn"))
            if !Set(when.sees).isDisjoint(with: ["person", "motion"]) { forMe("skip") }
        case "recognised":
            if home.subjects.isEmpty { 
                Text("Chưa có ai được đặt tên.")
                NavigationLink("Đặt tên cho người camera thấy") { KnownView(api: api) }
            } else {
                Several(title: "Ai, cái gì", none: tr("Mọi tên"), items: home.subjects.map { ($0.id, home.called($0), 0) }, chosen: $when.subjects)
                Faceless(api: api, home: home, ids: when.subjects, face: face)
            }
            places(tr("Mọi camera"))
            Toggle("Tính cả tên app đoán", isOn: Binding(get: { !when.sure }, set: { when.sure = !$0 }))
            if when.subjects.isEmpty { forMe("run") }
        case "stranger":
            Picker("Canh ở đâu", selection: Binding(get: { when.around ?? "" }, set: { (when.around, when.cameras, when.places) = ($0, [], []) })) {
                Text(Flow.around("indoor")).tag("indoor")
                Text(Flow.around("outdoor")).tag("outdoor")
                Text("Camera tôi chọn").tag("")
            }
            if let around = when.around, !around.isEmpty { guarded(around) } else { places(tr("Mọi camera")) }
            Picker("Báo khi nào", selection: Binding(get: { when.stays ?? 0 }, set: { when.stays = $0 })) {
                ForEach(Set([0, 5, 10, 15, 20, 30, 60, when.stays ?? 0]).sorted(), id: \.self) { Text($0 == 0 ? tr("Thấy là báo ngay") : tr("Quanh quẩn từ \(length($0 * 60))")).tag($0) }
            }
            Picker("Khi không thấy rõ mặt", selection: $when.sure) {
                Text("Không báo").tag(true)
                Text("Vẫn báo, dễ nhầm người nhà quay lưng").tag(false)
            }
            note("App so với khuôn mặt người nhà đã đăng ký, rồi quên ngay mặt người lạ. Người nhà chưa đăng ký khuôn mặt cũng tính là chưa quen.")
            HelpLink("strangers")
            NavigationLink("Xem ai đã đăng ký") { KnownView(api: api) }
        case "child":
            which
            Several(title: "Loại cảnh báo", none: tr("Mọi loại"), items: Flow.childAlerts.map { ($0, Flow.label($0), 0) }, chosen: $when.alerts)
            note("Cảnh báo của An toàn cho bé vẫn gửi như cũ. Luồng này làm thêm việc bạn chọn ở dưới, không thay người trông trẻ.")
        case "arrival":
            let people = home.subjects.filter { $0.kind == "person" && ($0.adminId ?? 0) == 0 }
            let known = home.subjects.filter { one in one.kind == "person" && one.id != when.child && !home.children.contains { $0.id == one.id } }
            let watched = home.children.contains { $0.id == when.child && $0.enabled && $0.cameras.keys.contains { when.cameras.isEmpty || when.cameras.contains($0) } }
            if !people.isEmpty {
                Picker("Bé nào", selection: Binding(get: { when.child }, set: { id in (when.child, when.subjects) = (id, when.subjects.filter { $0 != id }) })) {
                    Text(home.children.isEmpty ? "Chọn bé" : "Mọi bé trong An toàn cho bé").tag(0)
                    ForEach(people) { Text($0.name).tag($0.id) }
                }
            }
            Button("Thêm tên mới", systemImage: "plus", action: name)
            if !watched { Faceless(api: api, home: home, ids: [when.child], face: face) }
            Hours(from: $when.from, to: $when.to)
            Days(days: $when.days)
            Several(title: "Camera thấy bé về", none: tr("Mọi camera"), items: home.cameras.map { ($0.id, $0.name, 0) }, chosen: $when.cameras) { home.mark($0, ["person"]) }
            if !known.isEmpty { Several(title: "Ai thường đưa bé về", none: tr("Chưa chọn"), items: known.map { ($0.id, $0.name, 0) }, chosen: $when.subjects) }
            Several(title: "Báo khi nào", none: tr("Cả hai"), items: Flow.arrivals.map { ($0, Flow.label($0), 0) }, chosen: $when.alerts)
            note("Người đưa bé hiện là chưa nhận ra cho tới khi app nhớ khuôn mặt họ, hoặc bạn bấm tên họ trong ngày. Hôm nào bạn tự đón, bấm Bỏ qua ở luồng này.")
        case "sensor": sensors
        case "weather":
            let these = home.spots(when.becomes), rain = when.becomes == "rain"
            Picker("Khi nào", selection: Binding(get: { when.becomes ?? "rain" }, set: { home.choose(weather: $0, &when) })) { ForEach(Flow.weathers, id: \.self) { Text(Flow.label($0)).tag($0) } }
            if !these.isEmpty {
                Several(title: "Ở chỗ nào", none: tr("Chưa chọn"), items: these.map { one in
                    let camera = home.cameras.first { $0.id == one.cameraId }?.name ?? one.cameraId
                    return (one.id, one.name == camera ? one.name : "\(one.name), \(camera)", 0)
                }, chosen: Binding(get: { when.spots ?? [] }, set: { when.spots = $0 }))
            }
            if these.isEmpty { note(rain ? "Chưa có chỗ phơi nào được canh mưa." : "Chưa vẽ chỗ nào để xem nắng.") }
            else { note(rain ? "Lời nhắc mưa vẫn báo cả nhà như cũ. Luồng này làm thêm việc bạn chọn ở dưới. Mưa lúc không phơi đồ thì app không biết." : "App cần ít nhất 3 ngày nắng để học, và báo chậm khoảng 10 phút. Trời nhiều mây thì app coi là không biết.") }
            NavigationLink("Mở Thời tiết hôm nay") { SettingsPage(api: api, now: .weather) }
        case "checkin":
            note("Chạy khi nhân viên nhập mã của khách hoặc bấm tên khách ở màn hình quầy. Khách phải đăng ký và đồng ý trước.")
            Several(title: "Camera nhận khuôn mặt khách", none: tr("Chỉ dùng mã"), items: home.cameras.map { ($0.id, $0.name, 0) }, chosen: $when.cameras)
            note("Chọn camera nhìn thẳng mặt khách ở quầy. App so mặt mọi người tới đó với khách đã đồng ý, rồi quên ngay người khác. Hãy đặt thông báo ở quầy cho khách biết.")
            HelpLink("faces")
        default:
            DatePicker("Lúc", selection: wallTime($when.at), displayedComponents: .hourAndMinute)
            Days(days: $when.days)
        }
    }

    private func note(_ text: LocalizedStringKey) -> some View { Text(text).font(.subheadline).foregroundStyle(Color.muted) }

    @ViewBuilder
    private func places(_ none: String) -> some View {
        if !home.places.isEmpty { Several(title: "Ở khu vực", none: none, items: home.places.tree.map { ($0.0.id, $0.0.name, $0.1) }, chosen: $when.places) { home.mark($0, sees) } }
        Several(title: "Ở camera", none: when.places.isEmpty ? none : tr("Chưa chọn"), items: home.cameras.map { ($0.id, $0.name, 0) }, chosen: $when.cameras) { home.mark($0, sees) }
        NavigationLink("Camera làm được gì") { AbilitiesView(api: api, home: home) }
    }

    /// Which cameras an "every camera" stands for today, and which are left out and why.
    @ViewBuilder
    private func guarded(_ around: String) -> some View {
        let side = { (camera: Camera) in [camera.environment, camera.environmentGuess].compactMap(\.self).first { !$0.isEmpty } }
        let all = home.cameras.filter { side($0) == around }, on = all.filter { !home.unwatched.contains($0.id) }, off = all.filter { home.unwatched.contains($0.id) }, unsorted = home.cameras.filter { side($0) == nil }
        let names = { (cameras: [Camera]) in cameras.map(\.name).joined(separator: ", ") }
        if on.isEmpty { FitMark(fit: .no, text: tr("Chưa có camera nào")) } else { FitMark(fit: .good, text: tr("Đang có: \(names(on))")) }
        if !off.isEmpty {
            FitMark(fit: .off, text: tr("Đang tắt tìm người nên không canh: \(names(off))"))
            NavigationLink("Mở Nhận diện") { KnownView(api: api) }
        }
        if !unsorted.isEmpty { FitMark(fit: .unknown, text: tr("Chưa rõ trong nhà hay ngoài trời: \(names(unsorted))") + ". " + tr("Xếp ở trang Camera")) }
        let sites = home.places.filter { $0.parentId == 0 }
        if sites.count > 1 { Several(title: "Chỉ ở khu vực này", none: tr("Mọi nơi"), items: sites.map { ($0.id, $0.name, 0) }, chosen: $when.places) }
    }

    /// What to do about the admins who marked themselves; shown once there is one. usual is what nothing chosen means.
    @ViewBuilder
    private func forMe(_ usual: String) -> some View {
        let mes = home.subjects.filter { ($0.adminId ?? 0) != 0 }
        if !mes.isEmpty || when.me?.isEmpty == false {
            Picker("Khi chỉ có Tôi", selection: Binding(get: { when.me.flatMap { $0.isEmpty ? nil : $0 } ?? usual }, set: { when.me = $0 })) {
                Text("Bỏ qua, không chạy").tag("skip")
                Text("Vẫn chạy").tag("run")
            }
            if !mes.isEmpty { note("Tôi là \(mes.map(\.name).joined(separator: ", ")). App chưa chắc hoặc có người khác thì luồng vẫn chạy.") }
        }
    }

    @ViewBuilder
    private var sensors: some View {
        let sorts = home.sensors.reduce(into: [String]()) { if !$0.contains($1.sort) { $0.append($1.sort) } }
        let picked = home.sensors.filter { when.sensors?.contains($0.id) == true }
        if let mine = sort ?? picked.first?.sort ?? sorts.first {
            let these = home.sensors.filter { $0.sort == mine || when.sensors?.contains($0.id) == true }, words = home.turns(these, when.becomes) // a flow about any danger has several sorts at once
            if sorts.count > 1 { Picker("Loại cảm biến", selection: Binding(get: { mine }, set: { sort = $0; home.choose($0, &when) })) { ForEach(sorts, id: \.self) { Text($0).tag($0) } } }
            Several(title: "Cảm biến nào", none: tr("Chưa chọn"), items: these.map { ($0.id, $0.name, 0) }, chosen: Binding(get: { when.sensors ?? [] }, set: { when.sensors = $0 }))
            Picker("Khi nó", selection: Binding(get: { when.becomes ?? "" }, set: { when.becomes = $0 })) { ForEach(words, id: \.state) { Text($0.words).tag($0.state) } }
            if these.contains(where: \.counts), !words.contains(where: { ["high", "low"].contains($0.state) }) {
                note("Muốn chạy khi số đo vượt mức, hãy đặt mức cao hoặc thấp cho cảm biến trước.")
                NavigationLink("Mở Quản trị") { ManageView(api: api) }
            }
        } else {
            Text("Chưa có cảm biến nào. Cảm biến cửa, rò nước, khói nối qua cổng thiết bị.")
            NavigationLink("Nối cảm biến") { SettingsPage(api: api, now: .gadgets) }
        }
    }

    private var sees: [String] { when.kind == "seen" ? when.sees : ["person"] }

    @ViewBuilder
    private var which: some View {
        if home.children.count > 1 {
            Picker("Bé nào", selection: $when.child) {
                Text("Mọi bé").tag(0)
                ForEach(home.children) { Text($0.name).tag($0.id) }
            }
        }
    }
}

/// What a flow would have done on what the cameras saw. Nothing was sent.
private struct TrialRows: View {
    let api: API
    var trial: Flow.Trial

    var body: some View {
        Text(trial.upcoming == true ? tr("Luồng sẽ làm như sau") : trial.total > 0 ? tr("Luồng sẽ chạy \(String(trial.total)) lần trong 7 ngày qua") : tr("Luồng sẽ không chạy lần nào trong 7 ngày qua")).font(.headline)
        if !trial.note.isEmpty { Text(trial.note).font(.subheadline).foregroundStyle(Color.muted) }
        ForEach(trial.times.indices, id: \.self) { i in
            let one = trial.times[i]
            HStack(spacing: 12) {
                if let event = one.event { EventPicture(api: api, event: event).frame(width: 80, height: 45).clipShape(.rect(cornerRadius: 8)) } else { Image(systemName: "clock").foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true) }
                VStack(alignment: .leading) {
                    Text(one.text.isEmpty ? one.camera : one.text)
                    Text([when(one.at), one.text.isEmpty ? "" : one.camera].filter { !$0.isEmpty }.joined(separator: ", ")).font(.subheadline).foregroundStyle(Color.muted)
                }
            }
        }
        if trial.total > trial.times.count { Text("Chỉ hiện \(String(trial.times.count)) lần gần nhất.").font(.subheadline).foregroundStyle(Color.muted) }
    }
}

// MARK: - Leaving out

struct Skippable: Identifiable { var id: Int; var name: String; var skips: [Skip] }

/// Leaves a flow out today, or for some hours or days. It comes back by itself.
struct SkipView: View {
    let api: API
    @State var flow: Skippable
    @Environment(\.dismiss) private var dismiss
    @State private var why = ""
    @State private var from = Date(timeIntervalSince1970: TimeInterval(Skip.midnight))
    @State private var until = Date(timeIntervalSince1970: TimeInterval(Skip.midnight + 86340))
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                if !flow.skips.isEmpty {
                    Section {
                        ForEach(flow.skips.indices, id: \.self) { i in
                            let one = flow.skips[i]
                            HStack {
                                VStack(alignment: .leading) {
                                    Text("Bỏ qua \(one.span)")
                                    if !one.about.isEmpty { Text(one.about).font(.subheadline).foregroundStyle(Color.muted) }
                                }
                                Spacer()
                                Button("Chạy lại") { put(flow.skips.filter { $0 != one }) }.buttonStyle(.bordered)
                            }
                        }
                    }
                }
                Section {
                    LabeledContent("Lý do, không bắt buộc") { TextField("Hôm nay ba mẹ tự đón", text: $why).multilineTextAlignment(.trailing) }
                    if !flow.skips.contains(where: \.isNow) { GoButton(title: "Bỏ qua hôm nay", busy: busy) { put(flow.skips + [Skip(from: Int(Date().timeIntervalSince1970), until: Skip.midnight, why: why)]) } }
                } footer: { Text("Trong lúc bỏ qua, luồng này không báo gì. Hết giờ thì tự chạy lại.") }
                Section {
                    DisclosureGroup("Chọn ngày giờ khác") {
                        DatePicker("Từ", selection: $from, in: Date()...)
                        DatePicker("Đến hết", selection: $until, in: from...)
                        Button("Bỏ qua khoảng này") { put(flow.skips + [Skip(from: Int(from.timeIntervalSince1970), until: Int(until.timeIntervalSince1970) + 60, why: why)]) }
                    }
                }
            }
            .disabled(busy)
            .navigationTitle("Bỏ qua \"\(flow.name)\"").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .errorAlert($error)
        }
    }

    private func put(_ skips: [Skip]) {
        busy = true
        Task {
            defer { busy = false }
            do {
                flow.skips = try await api.send("PUT", "/api/automations/\(flow.id)/skips", skips)
                dismiss()
            } catch { self.error = error }
        }
    }
}

nonisolated struct WayHome: Codable, Identifiable {
    var id: Int
    var name, from, to: String
    var days: [Int]
    var skips: [Skip]
    var today: String // what was told today, "" for nothing yet
    var state: String // of today: seen, late or ""
}

/// On the page of the child: how today went, and the button to leave it out.
struct WayHomeRow: View {
    var way: WayHome
    var skip: () -> Void
    @Environment(Session.self) private var session

    var body: some View {
        let off = way.skips.first(where: \.isNow), late = way.state == "late" && off == nil
        HStack {
            Image(systemName: off != nil ? "calendar.badge.minus" : late ? "exclamationmark.triangle" : "house").foregroundStyle(late ? AnyShapeStyle(Color.alert) : AnyShapeStyle(.tint)).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(verbatim: "\(way.name), \(way.from) – \(way.to)").font(.subheadline).foregroundStyle(Color.muted)
                Text(words(off)).foregroundStyle(late ? Color.alertText : Color.primary)
                ForEach(way.skips.indices.filter { !way.skips[$0].isNow }, id: \.self) { Text("Sẽ bỏ qua \(way.skips[$0].words)").font(.subheadline).foregroundStyle(Color.muted) }
            }
            Spacer()
            if session.role != .viewer { Button(off == nil ? "Bỏ qua" : "Đổi", action: skip).buttonStyle(.bordered).accessibilityLabel(off == nil ? "Bỏ qua \(way.name)" : "Đổi lần bỏ qua \(way.name)") }
        }
    }

    private func words(_ off: Skip?) -> String {
        if let off { return tr("Đang bỏ qua \(off.words)") }
        if !way.today.isEmpty { return way.today }
        let now = Calendar.current.dateComponents([.weekday, .hour, .minute], from: Date())
        if !way.days.isEmpty, !way.days.contains((now.weekday ?? 1) - 1) { return tr("Hôm nay không chờ") }
        let time = String(format: "%02d:%02d", now.hour ?? 0, now.minute ?? 0)
        return time < way.from ? tr("Bắt đầu chờ từ \(way.from)") : time < way.to ? tr("Đang chờ bé về") : tr("Hôm nay chưa có tin")
    }
}

// MARK: - On the first screen

struct FlowsStrip: View {
    let api: API
    var flows: [Flow.Pinned]

    var body: some View {
        NavigationLink { FlowsView(api: api) } label: {
            HStack(spacing: 12) {
                Image(systemName: "arrow.triangle.branch").foregroundStyle(Color.alert).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 6) { ForEach(flows) { Lamp(mark: $0.state.mark, text: "\($0.name): \($0.state.text)") } }.multilineTextAlignment(.leading)
                Spacer()
                Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Color.muted).accessibilityHidden(true)
            }
            .padding(16).frame(maxWidth: .infinity).background(Color.card, in: .rect(cornerRadius: 18)).contentShape(.rect)
        }
        .buttonStyle(.plain).padding(.horizontal).accessibilityIdentifier("flows")
    }
}

/// What the flows on the first screen are doing.
struct FlowsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var flows: [Flow.Pinned]?
    @State private var skipping: Skippable?

    var body: some View {
        SoftForm {
            if let flows {
                ForEach(flows) { flow in
                    Section {
                        Lamp(mark: flow.state.mark, text: flow.state.text)
                        if flow.maySkip, flow.enabled { Button(flow.skips.contains(where: \.isNow) ? "Đổi lần bỏ qua" : "Bỏ qua", systemImage: "calendar.badge.minus") { skipping = Skippable(id: flow.id, name: flow.name, skips: flow.skips) } }
                        ForEach(flow.runs.indices, id: \.self) { RunRow(run: flow.runs[$0]) }
                        if flow.runs.isEmpty { Text("Chưa chạy lần nào").foregroundStyle(Color.muted) }
                    } header: { Label(flow.name, systemImage: Flow.symbol(flow.kind)) }
                }
                if flows.isEmpty { ContentUnavailableView("Chưa có luồng nào ở trang Nhà", systemImage: "arrow.triangle.branch", description: Text(session.role == .admin ? "Mở một luồng trong Cài đặt rồi gạt Hiện ở trang Nhà." : "Quản trị viên chọn luồng nào hiện ở đây.")) }
                if session.role == .admin { NavigationLink("Sửa trong Cài đặt") { SettingsPage(api: api, now: .automations) } }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Tự động hoá").navigationBarTitleDisplayMode(.inline).tip("automations")
        .sheet(item: $skipping, onDismiss: { Task { await load() } }) { SkipView(api: api, flow: $0) }
        .refreshable { await load() }
        .task { repeat { await load() } while (try? await Task.sleep(for: .seconds(10))) != nil }
    }

    private func load() async { flows = (try? await api.get("/api/menu")) ?? flows }
}

// MARK: - The counter

nonisolated struct Counter: Codable {
    nonisolated struct Card: Codable, Identifiable { var id: Int; var flow, text: String; var guess: Bool; var at: Int }
    nonisolated struct Customer: Codable, Identifiable, Equatable {
        var id = 0
        var name = ""
        var note = ""
        var code = ""
        var agreed: Bool? // sent for a new one
        var faces: Int? // pictures of the face that were taken, for those who agreed to that too
    }
    var cards: [Card] = []
    var customers: [Customer] = []
    var used = false
    var checkin = false // a flow for regulars is on
    var faces: Bool? // and it has a camera that looks for them
}

struct CounterView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var counter: Counter?
    @State private var code = ""
    @State private var find = ""
    @State private var busy = false
    @State private var editing: Counter.Customer?
    @State private var removing: Counter.Customer?
    @State private var facing: Counter.Customer?
    @State private var error: Error?

    private nonisolated struct Arrived: Encodable { var id = 0; var code = "" }

    var body: some View {
        SoftForm {
            if let counter {
                Section("Cần chuẩn bị") {
                    ForEach(counter.cards.reversed()) { card in
                        VStack(alignment: .leading, spacing: 8) {
                            Text(verbatim: "\(card.flow), \(clock(card.at))").font(.subheadline).foregroundStyle(Color.muted)
                            Text(card.text).font(.title2.bold())
                            if card.guess { Text("App đoán tên này, chưa ai xác nhận.").font(.subheadline).foregroundStyle(Color.alertText) }
                            Button { run { try await api.perform("POST", "/api/counter/\(card.id)/done") } } label: { Label("Xong", systemImage: "checkmark").frame(maxWidth: .infinity, minHeight: 30) }.prominent().accessibilityLabel("Xong: \(card.text)")
                        }
                    }
                    if counter.cards.isEmpty { ContentUnavailableView("Chưa có gì cần chuẩn bị", systemImage: "display", description: Text("Thẻ hiện ở đây khi khách quen tới quầy hoặc một luồng gửi lên.")) }
                }
                Section {
                    HStack {
                        TextField("Mã khách 6 số", text: $code).keyboardType(.numberPad).monospacedDigit()
                        Button("Nhập") { arrived(Arrived(code: code)) }.buttonStyle(.bordered).disabled(busy || code.count != 6)
                    }
                    if counter.customers.count > 8 { TextField("Tìm khách", text: $find) }
                    let shown = counter.customers.filter { find.isEmpty || "\($0.name) \($0.note)".localizedStandardContains(find) }
                    ForEach(shown) { customer($0) }
                    if shown.isEmpty { Text(counter.customers.isEmpty ? "Chưa có khách quen nào. Thêm khách khi họ đồng ý." : "Không có khách nào khớp.").foregroundStyle(Color.muted) }
                    Button("Thêm khách", systemImage: "plus") { editing = .init() }
                } header: { TipHeader("Khách tới quầy", "counter") } footer: {
                    if !counter.checkin { Text(session.role == .admin ? "Chưa bật luồng nào cho khách quen, nên bấm Đã tới chưa có tác dụng. Hãy bật mẫu Khách quen tới quầy trong Tự động hoá." : "Chưa bật luồng nào cho khách quen, nên bấm Đã tới chưa có tác dụng. Hãy nhờ quản trị viên bật mẫu Khách quen tới quầy.") }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Màn hình quầy").navigationBarTitleDisplayMode(.inline)
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { CustomerForm(api: api, next: $0) }
        .sheet(item: $facing) { one in
            FaceForm(api: api, name: one.name, faces: one.faces ?? 0, path: "/api/customers/\(one.id)/faces", help: "faces",
                     consents: [("1", tr("Khách đồng ý cho quán dùng khuôn mặt để nhận ra mình khi tới. App chỉ giữ dãy số mô tả khuôn mặt, không giữ ảnh, và xoá khi khách yêu cầu. Không đồng ý thì vẫn dùng mã."))],
                     notes: [tr("Không đăng ký cho trẻ em.")] + (counter?.faces == true ? [] : [session.role == .admin ? tr("Chưa có camera nào được chọn để nhận khuôn mặt. Hãy chọn trong luồng Khách quen tới quầy ở Tự động hoá.") : tr("Chưa có camera nào được chọn để nhận khuôn mặt. Hãy nhờ quản trị viên chọn trong luồng Khách quen tới quầy.")]),
                     loses: tr("Khách vẫn dùng được mã. Muốn nhận khuôn mặt lại thì phải hỏi và chụp lại.")) { await load() }
        }
        .confirmationDialog("Xoá \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { one in
            Button("Xoá", role: .destructive) { run { try await api.perform("DELETE", "/api/customers/\(one.id)") } }
        } message: { _ in Text("Tên, món quen, mã, khuôn mặt và lịch sử của khách bị xoá hẳn.") }
        .task { repeat { await load() } while (try? await Task.sleep(for: .seconds(5))) != nil }
        .errorAlert($error)
    }

    private func customer(_ one: Counter.Customer) -> some View {
        HStack {
            VStack(alignment: .leading) {
                Text(one.name).font(.headline)
                Text([one.note, tr("mã \(one.code)"), (one.faces ?? 0) > 0 ? tr("đã đăng ký khuôn mặt") : ""].filter { !$0.isEmpty }.joined(separator: ", ")).font(.subheadline).foregroundStyle(Color.muted)
            }
            Spacer()
            Button("Đã tới") { arrived(Arrived(id: one.id)) }.buttonStyle(.bordered).disabled(busy).accessibilityLabel("\(one.name) đã tới")
            Menu {
                Button("Sửa", systemImage: "pencil") { editing = one }
                Button("Khuôn mặt", systemImage: "faceid") { facing = one }
                Button("Xoá", systemImage: "trash", role: .destructive) { removing = one }
            } label: { Label("Tuỳ chọn cho \(one.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
        }
    }

    private func arrived(_ who: Arrived) { run { try await api.perform("POST", "/api/counter/checkin", who); code = "" } }

    private func load() async { counter = (try? await api.get("/api/counter")) ?? counter }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await work() } catch { self.error = error }
            busy = false
            await load()
        }
    }
}

private struct CustomerForm: View {
    let api: API
    @State var next: Counter.Customer
    @Environment(\.dismiss) private var dismiss
    @State private var original: Counter.Customer?
    @State private var agreed = false
    @State private var saved: Counter.Customer? // a new one, whose code is shown
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                if let saved {
                    Section {
                        Text(saved.code).font(.largeTitle.bold().monospacedDigit()).frame(maxWidth: .infinity)
                        GoButton(title: "Xong", busy: false) { dismiss() }
                    } header: { Text("Mã của \(saved.name)") } footer: { Text("Đưa mã này cho khách. Lần sau khách chỉ cần đọc mã ở quầy.") }
                } else {
                    Section {
                        LabeledContent("Tên khách") { TextField("Chị Lan", text: $next.name).multilineTextAlignment(.trailing) }
                        LabeledContent("Món quen, ghi chú") { TextField("Cà phê sữa ít đường", text: $next.note).multilineTextAlignment(.trailing) }
                        if next.id == 0 { Toggle(isOn: $agreed) { Text("Khách đồng ý cho quán lưu tên và món quen để phục vụ nhanh hơn. Khách đòi xoá lúc nào cũng được.").font(.subheadline) } }
                    }
                    Section { GoButton(title: "Lưu", busy: busy, action: save).disabled(busy || next.name.trimmingCharacters(in: .whitespaces).isEmpty || next.id == 0 && !agreed) }
                }
            }
            .navigationTitle(next.id == 0 ? tr("Thêm khách quen") : tr("Sửa \(original?.name ?? next.name)")).navigationBarTitleDisplayMode(.inline)
            .cancels(saved == nil && original != nil && next != original, busy: busy)
            .errorAlert($error)
        }
        .onAppear { original = original ?? next }
    }

    private func save() {
        busy = true
        var body = next
        body.agreed = agreed
        Task {
            defer { busy = false }
            do {
                let kept: Counter.Customer = try await api.send(next.id == 0 ? "POST" : "PUT", next.id == 0 ? "/api/customers" : "/api/customers/\(next.id)", body)
                if next.id == 0 { saved = kept } else { dismiss() }
            } catch { self.error = error }
        }
    }
}
