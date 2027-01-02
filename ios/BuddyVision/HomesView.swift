import SwiftUI

// Several homes under one server: how each is doing, the rules they follow, lights, sirens and curtains, and Hoạt động thường nhật.

nonisolated struct Homes: Codable {
    nonisolated struct Rules: Codable, Equatable {
        var tellLost: Bool // the family hears when the whole home is cut off
        var lostMinutes: Int
        var keep: Bool
        var kinds: [String]
        var days: Int
    }
    nonisolated struct Home: Codable, Identifiable {
        var id: Int // 0 is the home the server is in
        var name: String
        var online, waiting: Bool
        var lastSeen: Int
        var cameras: [String]
        var rules: Rules? // for admins, and not for home 0
        var own: Bool // it has its own rules
        var locked: Bool? // an admin shut its machine out
        var title: String { id == 0 ? tr("Nhà có máy chủ") : name }
    }
    var homes: [Home] = []
    var rules: Rules?
}

nonisolated struct Gadget: Codable, Identifiable {
    var id: Int
    var name, kind, cameraId, option, on, off: String
    var isOn: Bool
    var offAt, switchedAt: Int
    var problem: String
    var node: Int? // the home it is in; an older server says nothing
    var device: String? // at the gateway there, when there is no camera
    var level: Double? // brightness of a light or how far a curtain is open, as the device says
    var dims, stops: Bool? // a light that can be set to a brightness; a curtain that can be stopped on its way
    var sure: Bool? // only when adding: the admin says that it is a curtain, where the device doesn't
    var key: String { cameraId + (device ?? "") + option + on } // one that isn't added yet has no number

    static let kinds = ["light", "siren", "lock", "curtain"]
    /// A later server's kind is shown by its name, with nothing to press.
    var known: Bool { Self.kinds.contains(kind) }
    static func label(_ kind: String) -> String {
        switch kind {
        case "light": tr("Đèn")
        case "siren": tr("Còi")
        case "lock": tr("Khoá cửa")
        case "curtain": tr("Rèm")
        default: tr("Thiết bị")
        }
    }
    static func symbol(_ kind: String) -> String { ["light": "lightbulb", "siren": "light.beacon.max", "lock": "lock", "curtain": "blinds.vertical.closed"][kind] ?? "powerplug" }

    var state: String {
        if !problem.isEmpty { return problem }
        if kind == "curtain" {
            guard let level else { return tr("Chưa rõ đang mở bao nhiêu") }
            return level <= 0 ? tr("Đã đóng") : level >= 100 ? tr("Đã mở hết") : tr("Đang để mở \("\(Int(level.rounded()))%")")
        }
        if isOn { return offAt > 0 ? tr("Đang bật, tự tắt lúc \(clock(offAt))") : tr("Đang bật") }
        if switchedAt == 0 { return tr("Chưa bấm lần nào") }
        return kind == "lock" ? tr("Mở gần nhất \(when(switchedAt))") : tr("Đã tắt \(when(switchedAt))")
    }
}

nonisolated struct Rhythm: Codable {
    nonisolated struct Choice: Codable, Equatable { var cameras: [String] = [], people: [Int] = [] }
    nonisolated struct Person: Codable, Identifiable { var id: Int; var name: String }
    nonisolated struct Now: Codable {
        var name, state, usual: String // state: started, waiting, late, learning or unknown
        var at, days, needs: Int

        var words: String {
            switch state {
            case "started": tr("Đã bắt đầu ngày mới, thấy có người từ \(clock(at))")
            case "waiting": tr("Chưa thấy ai, vẫn trong giờ thường lệ")
            case "late": tr("Hôm nay khác mọi ngày: chưa thấy ai")
            case "learning": tr("Đang làm quen, mới có \(days) trên \(needs) ngày")
            default: tr("Không biết: camera không nhìn thấy trọn buổi sáng")
            }
        }
        var mark: Mark { ["started": .good, "late": .bad][state] ?? .quiet }
    }
    var mine: Choice?
    var now: Now? // what everybody sees of mine
    var people: [Person] = []
    var shared: [Now] = []

    /// Mine first, without a name.
    var seen: [Now] {
        guard var now else { return shared }
        now.name = ""
        return [now] + shared
    }
}

nonisolated func clock(_ at: Int) -> String { Date(timeIntervalSince1970: TimeInterval(at)).formatted(date: .omitted, time: .shortened) }

nonisolated func length(_ seconds: Int) -> String {
    seconds < 60 ? tr("\(seconds) giây") : seconds < 3600 ? tr("\(seconds / 60) phút") : seconds == 3600 ? tr("1 giờ") : tr("\(seconds / 3600) giờ")
}

/// How something is doing, by colour and shape. The words beside it say the same.
nonisolated enum Mark { case good, bad, quiet }

struct Lamp: View {
    var mark: Mark
    var text: String

    var body: some View {
        Label { Text(text) } icon: {
            Image(systemName: mark == .quiet ? "diamond" : "diamond.fill").font(.caption).foregroundStyle(mark == .good ? AnyShapeStyle(.tint) : mark == .bad ? AnyShapeStyle(Color.alert) : AnyShapeStyle(Color.muted))
        }
    }
}

/// What the page and the first screen show. One part that fails leaves the others as they were.
struct HomesNews {
    var homes = Homes()
    var gadgets: [Gadget] = []
    var rhythm = Rhythm()

    func loaded(_ api: API) async -> HomesNews {
        async let homes: Homes? = try? api.get("/api/homes")
        async let gadgets: [Gadget]? = try? api.get("/api/gadgets")
        async let rhythm: Rhythm? = try? api.get("/api/rhythm")
        let fresh = await (homes, gadgets, rhythm)
        return HomesNews(homes: fresh.0 ?? self.homes, gadgets: fresh.1 ?? self.gadgets, rhythm: fresh.2 ?? self.rhythm)
    }

    /// Anybody with something to see there gets the page. An older server has none.
    func worth(_ role: Role) -> Bool {
        !homes.homes.isEmpty && (role == .admin || homes.homes.contains { $0.id != 0 } || !gadgets.isEmpty || rhythm.mine != nil || !rhythm.shared.isEmpty)
    }

    /// News from another home or from a loved one.
    var words: [(mark: Mark, text: String)] {
        rhythm.shared.map { ($0.mark, "\($0.name): \($0.words)") }
            + homes.homes.filter { $0.id != 0 && !$0.waiting && $0.locked != true && !$0.online }.map { (.bad, tr("\($0.name) mất kết nối từ \(when($0.lastSeen))")) }
    }
}

/// On the first screen; on a phone nothing else leads to the page.
struct HomesStrip: View {
    let api: API
    var news: HomesNews

    var body: some View {
        NavigationLink { HomesView(api: api) } label: {
            HStack(spacing: 12) {
                Image(systemName: "house").foregroundStyle(Color.alert).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 6) {
                    if news.words.isEmpty { Text(.sites) }
                    ForEach(news.words.indices, id: \.self) { Lamp(mark: news.words[$0].mark, text: news.words[$0].text) }
                }
                .multilineTextAlignment(.leading)
                Spacer()
                Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Color.muted).accessibilityHidden(true)
            }
            .padding(16).frame(maxWidth: .infinity).background(Color.card, in: .rect(cornerRadius: 18)).contentShape(.rect)
        }
        .buttonStyle(.plain).padding(.horizontal).accessibilityIdentifier("homes")
    }
}

// MARK: - The page for every day

struct HomesView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var news = HomesNews()
    @State private var cameras: [Camera] = []
    @State private var events: [CameraEvent] = []
    @State private var loaded = false

    var body: some View {
        SoftForm {
            if !loaded { ProgressView().frame(maxWidth: .infinity) } else {
                Section {
                    let seen = news.rhythm.seen
                    ForEach(seen.indices, id: \.self) { i in
                        let one = seen[i]
                        VStack(alignment: .leading, spacing: 4) {
                            Text(one.name.isEmpty ? "Nhà của bạn" : "Nhà của \(one.name)").font(.headline)
                            Lamp(mark: one.mark, text: one.words)
                            if !one.usual.isEmpty { Text("Thường từ khoảng \(one.usual).").font(.subheadline).foregroundStyle(Color.muted) }
                        }
                        .accessibilityElement(children: .combine)
                    }
                    if seen.isEmpty { Text("Chưa ai chia sẻ hoạt động thường nhật với bạn. Người sống ở đó tự bật trong Cài đặt của họ.").foregroundStyle(Color.muted) }
                    NavigationLink(news.rhythm.mine == nil ? "Bật cho nhà tôi" : "Của tôi") { RhythmView(api: api) }
                } header: { TipHeader("Hoạt động thường nhật", "rhythm") }
                ForEach(homes) { home($0) }
                if homes.isEmpty {
                    ContentUnavailableView { Label("Chưa có nhà nào", systemImage: "house") } description: { Text("Bạn chưa được xem camera ở nhà nào.") } actions: { Button("Thử lại") { Task { await load() } } }
                }
                if session.role == .admin {
                    Section {
                        NavigationLink("Quản trị") { ManageView(api: api) }
                        if news.homes.homes.contains(where: { $0.id != 0 }) { NavigationLink("Quy tắc") { HomeRulesView(api: api) } }
                    } footer: {
                        if !news.homes.homes.contains(where: { $0.id != 0 }) { Text("Nối thêm nhà khác bằng một thiết bị nhỏ luôn bật ở đó, như Raspberry Pi 4.") }
                    }
                }
            }
        }
        .navigationTitle(.sites).navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .task {
            repeat { await load() } while (try? await Task.sleep(for: .seconds(30))) != nil
        }
    }

    private var homes: [Homes.Home] { news.homes.homes.filter { session.role == .admin || !$0.cameras.isEmpty } }

    private func home(_ home: Homes.Home) -> some View {
        let mine = cameras.filter { home.cameras.contains($0.id) }, lost = mine.count { $0.offline == true }
        return Section {
            Lamp(mark: home.waiting || home.locked == true ? .quiet : home.online ? .good : .bad, text: home.waiting ? tr("Chờ nối lần đầu") : home.locked == true ? tr("Đã khoá") : home.online ? tr("Đang kết nối") : tr("Mất kết nối từ \(when(home.lastSeen))"))
            LabeledContent("Camera") {
                // A home that is cut off says nothing about its cameras.
                Text(mine.isEmpty ? tr("Chưa có") : !home.online ? tr("\(mine.count) camera, chưa rõ còn chạy không") : lost > 0 ? tr("\(mine.count) camera, \(String(lost)) mất kết nối") : tr("\(mine.count) camera, đều đang chạy"))
            }
            if let last = events.first(where: { home.cameras.contains($0.cameraId) }), let camera = mine.first(where: { $0.id == last.cameraId }) {
                NavigationLink { CameraView(api: api, camera: camera) } label: { LabeledContent("Vừa xảy ra", value: "\(last.cameraName), \(when(last.at))") }
            }
            ForEach(news.gadgets.filter { $0.cameraId.isEmpty ? $0.node == home.id : home.cameras.contains($0.cameraId) }) { GadgetRow(api: api, gadget: $0) { await load() } }
        } header: { Text(home.title) }
    }

    private func load() async {
        news = await news.loaded(api)
        cameras = (try? await api.get("/api/cameras")) ?? cameras
        events = (try? await api.get("/api/events")) ?? events
        loaded = true
    }
}

/// Switches a light, a siren or a lock, and moves a curtain. The camera does not say back whether it worked, so the row tells the last command.
struct GadgetRow: View {
    nonisolated struct Order: Encodable {
        var on: Bool?
        var level: Int?
        var stop: Bool?
    }

    let api: API
    var gadget: Gadget
    var changed: () async -> Void
    @Environment(Session.self) private var session
    @State private var asking = false
    @State private var sending = 0 // orders on their way: they can overlap, since "Dừng" stays pressable
    @State private var newest = 0
    @State private var unsent = false // the slider was moved since the last order
    @State private var error: Error?
    @State private var dragged: Double? // where the slider is until the device has been asked again, so that a reload doesn't move it
    @State private var held = false
    @State private var waiting: Task<Void, Never>?

    var body: some View {
        let may = session.role == .admin || session.role == .operate && gadget.kind != "lock"
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Image(systemName: Gadget.symbol(gadget.kind)).foregroundStyle(.tint).frame(width: 28).accessibilityHidden(true)
                VStack(alignment: .leading) {
                    Text(gadget.name)
                    if gadget.known { Text(sending > 0 ? tr("Đang gửi…") : gadget.state).font(.subheadline).foregroundStyle(gadget.problem.isEmpty ? AnyShapeStyle(Color.muted) : AnyShapeStyle(.primary)) }
                }
                Spacer()
                if sending > 0 { ProgressView() } else if may {
                    if gadget.kind == "lock" { button("Mở", "Mở \(gadget.name)") { asking = true } } else if gadget.kind == "light" || gadget.kind == "siren" {
                        if !gadget.isOn { button("Bật", "Bật \(gadget.name)") { if gadget.kind == "siren" { asking = true } else { press(Order(on: true)) } } }
                        if gadget.isOn || !gadget.problem.isEmpty { button("Tắt", "Tắt \(gadget.name)") { press(Order(on: false)) } }
                    }
                }
            }
            if may, gadget.kind == "curtain" {
                HStack(spacing: 12) {
                    button("Mở", "Mở \(gadget.name)") { press(Order(on: true)) }.disabled(sending > 0)
                    if gadget.stops == true { button("Dừng", "Dừng \(gadget.name)") { press(Order(stop: true)) } }
                    button("Đóng", "Đóng \(gadget.name)") { press(Order(on: false)) }.disabled(sending > 0)
                }
                slider(tr("Độ mở"), "curtain", from: 0) { Order(level: $0) }
            }
            if may, gadget.kind == "light", gadget.dims == true { slider(tr("Độ sáng"), "dim", from: 1) { Order(on: true, level: $0) } }
        }
        .confirmationDialog(gadget.kind == "lock" ? "Mở \(gadget.name)?" : "Bật \(gadget.name)?", isPresented: $asking, titleVisibility: .visible) {
            Button(gadget.kind == "lock" ? "Mở" : "Bật") { press(Order(on: true)) }
        } message: { Text(gadget.kind == "lock" ? "Khoá tự đóng lại sau 10 giây." : "Còi tự tắt sau 1 phút.") }
        .errorAlert($error)
    }

    private func button(_ title: LocalizedStringKey, _ label: LocalizedStringKey, action: @escaping () -> Void) -> some View {
        Button(action: action) { Text(title).frame(minWidth: 30, minHeight: 30) }.buttonStyle(.bordered).accessibilityLabel(label)
    }

    private func slider(_ name: String, _ help: String, from: Double, _ order: @escaping (Int) -> Order) -> some View {
        let at = shown(from)
        return VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(name).font(.subheadline)
                Tip(help)
                Spacer()
                if let at { Text(verbatim: "\(Int(at))%").font(.subheadline).foregroundStyle(Color.muted) }
            }
            Slider(value: Binding(get: { at ?? from }, set: { move($0.rounded(), from, order) }), in: from ... 100) { editing in
                held = editing
                if editing { dragged = dragged ?? shown(from); wait(order) } else { waiting?.cancel(); waiting = nil; release(order) }
            }
            .frame(minHeight: 44)
            .accessibilityLabel(Text(verbatim: "\(name) \(gadget.name)"))
            .accessibilityValue(Text(verbatim: at.map { "\(Int($0))%" } ?? ""))
        }
    }

    /// The order goes when the slider is let go. VoiceOver never lets go, and SwiftUI sometimes never reports the release
    /// of a drag (2 of 8 first drags on the simulator), so a slider that stays unchanged for a while counts as let go.
    private func move(_ value: Double, _ from: Double, _ order: @escaping (Int) -> Order) {
        guard value != (shown(from) ?? from) else { return } // a touch that only scrolls past changes nothing
        (dragged, unsent) = (value, true)
        wait(order)
    }

    private func wait(_ order: @escaping (Int) -> Order) {
        waiting?.cancel()
        waiting = Task {
            try? await Task.sleep(for: .seconds(held ? 1.5 : 0.6)) // longer under a finger that may only be resting
            guard !Task.isCancelled else { return }
            waiting = nil
            release(order)
        }
    }

    private func release(_ order: (Int) -> Order) {
        if unsent, let dragged { press(order(Int(dragged))) } else if sending == 0 { dragged = nil }
    }

    private func shown(_ from: Double) -> Double? { (dragged ?? gadget.level).map { min(100, max(from, $0.rounded())) } }

    /// Whatever is pressed replaces a slider order that still waits.
    private func press(_ order: Order) {
        waiting?.cancel()
        waiting = nil
        unsent = false
        sending += 1
        newest += 1
        let mine = newest
        Task {
            do { try await api.perform("POST", "/api/gadgets/\(gadget.id)/switch", order) } catch { self.error = error }
            await changed()
            sending -= 1
            if sending == 0, waiting == nil { dragged = nil }
            guard mine == newest else { return }
            guard gadget.kind == "curtain" else { return }
            try? await Task.sleep(for: .seconds(8)) // it is on its way for a while
            if mine == newest { await changed() }
        }
    }
}

// MARK: - Hoạt động thường nhật

struct RhythmView: View {
    let api: API
    @State private var rhythm: Rhythm?
    @State private var cameras: [Camera] = []
    @State private var choosing = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let rhythm {
                Section {
                    if let mine = rhythm.mine {
                        Lamp(mark: .good, text: tr("Đang bật"))
                        if let now = rhythm.now { LabeledContent("Hôm nay", value: now.words) }
                        LabeledContent("Ai được xem", value: names(rhythm.people.filter { mine.people.contains($0.id) }.map(\.name)) ?? tr("Chỉ mình bạn"))
                        LabeledContent("Camera", value: names(cameras.filter { mine.cameras.contains($0.id) }.map(\.name)) ?? tr("Không còn camera nào"))
                        Button("Đổi lựa chọn") { choosing = true }
                        Button("Tắt", role: .destructive) { turnOff() }.removes()
                    } else {
                        Lamp(mark: .quiet, text: tr("Đang tắt"))
                        if cameras.isEmpty { Text("Bạn chưa được xem camera nào.").foregroundStyle(Color.muted) } else { GoButton(title: "Bật hoạt động thường nhật", busy: false) { choosing = true } }
                    }
                } footer: {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("Mỗi sáng người thân biết nhà bạn đã bắt đầu ngày mới, không cần xem camera. Bật được ở nhà này và ở nhà từ xa. Mỗi người tự bật trên tài khoản của mình, không ai bật thay, kể cả quản trị viên.")
                        if rhythm.mine != nil { Text("App cần 7 ngày để làm quen. Chưa có thông báo đẩy, hãy xem ở trang Địa điểm.") }
                    }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Hoạt động thường nhật của tôi").navigationBarTitleDisplayMode(.inline).tip("rhythm")
        .sheet(isPresented: $choosing, onDismiss: { Task { await load() } }) {
            if let rhythm { RhythmForm(api: api, cameras: cameras, people: rhythm.people, isOn: rhythm.mine != nil, next: rhythm.mine ?? .init()) }
        }
        .task { await load() }
        .errorAlert($error)
    }

    private func names(_ list: [String]) -> String? { list.isEmpty ? nil : list.joined(separator: ", ") }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            rhythm = try await api.get("/api/rhythm")
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func turnOff() {
        Task {
            do { try await api.perform("DELETE", "/api/rhythm") } catch { self.error = error }
            await load()
        }
    }
}

private struct RhythmForm: View {
    let api: API
    var cameras: [Camera]
    var people: [Rhythm.Person]
    var isOn: Bool
    @State var next: Rhythm.Choice
    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @State private var original: Rhythm.Choice?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Text("Bạn và người bạn chọn chỉ thấy một dòng: nhà đã bắt đầu ngày mới, chưa, hay app không biết. Hoạt động thường nhật không gửi hình và không cho biết ai làm gì.")
                Section {
                    ForEach(session.layout.sorted(cameras)) { camera in Toggle(camera.name, isOn: has(\.cameras, camera.id)) }
                } header: { Text("Camera nơi bạn hay đi qua buổi sáng") } footer: { Text("Camera phải tự nhận ra người. Phòng khách hoặc bếp là hợp nhất.") }
                Section("Cho ai khác xem, không bắt buộc") {
                    ForEach(people) { person in Toggle(person.name, isOn: has(\.people, person.id)) }
                    if people.isEmpty { 
                        Text("Bạn luôn xem được của mình. Người thân hiện ở đây sau khi được thêm và đăng nhập lần đầu.").foregroundStyle(Color.muted)
                        if session.role == .admin { NavigationLink("Thêm người") { SettingsPage(api: api, now: .users) } }
                    }
                }
                Section { GoButton(title: isOn ? "Lưu" : "Tôi đồng ý bật", busy: busy, action: save).disabled(busy || next.cameras.isEmpty) } footer: { if next.cameras.isEmpty { Text("Hãy chọn ít nhất một camera ở trên.") } }
            }
            .navigationTitle("Hoạt động thường nhật của tôi").navigationBarTitleDisplayMode(.inline)
            .cancels(original != nil && next != original, busy: busy)
            .errorAlert($error)
        }
        .onAppear { original = original ?? next }
    }

    private func has<ID: Equatable>(_ list: WritableKeyPath<Rhythm.Choice, [ID]>, _ id: ID) -> Binding<Bool> {
        Binding { next[keyPath: list].contains(id) } set: { on in if on { next[keyPath: list].append(id) } else { next[keyPath: list].removeAll { $0 == id } } }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do { try await api.perform("PUT", "/api/rhythm", next); dismiss() } catch { self.error = error }
        }
    }
}

// MARK: - Lights, sirens, curtains and locks

struct GadgetsView: View {
    nonisolated struct Search: Codable { var found: [Gadget]; var silent: [String] }

    let api: API
    @State private var gates = Gateways()
    @State private var cameras: [Camera] = []
    @State private var offer: Search?
    @State private var searching = false
    @State private var editing: Editing?
    @State private var removing: Gadget?
    @State private var error: Error?

    private struct Editing: Identifiable { var gadget: Gadget; var id: String { "\(gadget.id)" + gadget.key } }

    var body: some View {
        SoftForm {
            if let gadgets = gates.gadgets {
                Section {
                    ForEach(gadgets) { gadget in
                        HStack {
                            Image(systemName: Gadget.symbol(gadget.kind)).foregroundStyle(.tint).frame(width: 28).accessibilityHidden(true)
                            VStack(alignment: .leading) {
                                Text(gadget.name)
                                Text(verbatim: "\(Gadget.label(gadget.kind)), \(beside(gadget))").font(.subheadline).foregroundStyle(Color.muted)
                            }
                            Spacer()
                            Menu {
                                if gadget.known { Button("Sửa", systemImage: "pencil") { editing = Editing(gadget: gadget) } }
                                Button("Gỡ", systemImage: "trash", role: .destructive) { removing = gadget }
                            } label: { Label("Tuỳ chọn cho \(gadget.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
                        }
                    }
                    if gadgets.isEmpty { Text("Chưa có thiết bị nào.") }
                    GoButton(title: "Tìm trên camera", busy: searching, action: search).disabled(searching)
                } footer: { Text("Đèn, còi, khoá, rèm nối vào camera hoặc cổng thiết bị bên dưới. Lời nhắc và Tự động hoá bật được đèn và còi, kể cả khi camera thấy người ở nhà khác.") }
                if let offer {
                    Section("Tìm thấy") {
                        ForEach(offer.found, id: \.key) { gadget in
                            HStack {
                                VStack(alignment: .leading) {
                                    Text(name(gadget.cameraId))
                                    Text(gadget.option.hasPrefix("relay/") ? "Ngõ ra \(gadget.name)" : "Lệnh \(gadget.name)").font(.subheadline).foregroundStyle(Color.muted)
                                }
                                Spacer()
                                Button("Thêm") { editing = Editing(gadget: gadget) }.buttonStyle(.bordered).frame(minHeight: 44).accessibilityLabel("Thêm \(gadget.name) của \(name(gadget.cameraId))")
                            }
                        }
                        if offer.found.isEmpty { Text("Không camera nào có thêm ngõ ra hoặc lệnh bật tắt.") }
                        if !offer.silent.isEmpty { Label("Chưa hỏi được: \(offer.silent.map(name).joined(separator: ", "))", systemImage: "exclamationmark.triangle") }
                    }
                }
                GatewaySections(api: api, gates: gates, error: $error)
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Thiết bị thông minh").navigationBarTitleDisplayMode(.inline).tip("gadgets")
        .sheet(item: $editing) { one in
            GadgetForm(api: api, gadget: one.gadget, camera: name(one.gadget.cameraId)) {
                offer?.found.removeAll { $0.key == one.gadget.key }
                await load()
            }
        }
        .confirmationDialog("Gỡ \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { gadget in
            Button("Gỡ", role: .destructive) {
                Task {
                    do { try await api.perform("DELETE", "/api/gadgets/\(gadget.id)") } catch { self.error = error }
                    await load()
                }
            }
        } message: { _ in Text("Lời nhắc sẽ không bật thiết bị này nữa.") }
        .task { await load() }
        .modifier(KeepsGateways(gates: gates, api: api, error: $error))
        .errorAlert($error)
    }

    private func name(_ id: String) -> String { cameras.first { $0.id == id }?.name ?? id }
    private func beside(_ gadget: Gadget) -> String { !gadget.cameraId.isEmpty ? name(gadget.cameraId) : gates.homes.homes.count > 1 ? gates.name(gadget.node ?? 0) : tr("Cổng thiết bị") }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            gates.gadgets = try await api.get("/api/gadgets")
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func search() {
        searching = true
        Task {
            defer { searching = false }
            do { offer = try await api.get("/api/gadgets/found") } catch where !error.isCancellation { self.error = error } catch {}
        }
    }
}

private struct GadgetForm: View {
    let api: API
    @State var gadget: Gadget
    var camera: String
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var typed = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    Picker("Đây là", selection: $gadget.kind) { ForEach(Gadget.kinds.filter { ($0 == "curtain") == (gadget.kind == "curtain") && ($0 != "lock" || !gadget.cameraId.isEmpty) }, id: \.self) { Label(Gadget.label($0), systemImage: Gadget.symbol($0)).tag($0) } }
                    LabeledContent("Tên gọi") { TextField("Đèn sân", text: $name).multilineTextAlignment(.trailing) }
                } header: {
                    if !gadget.cameraId.isEmpty { Text("Nối với camera \(camera). Camera không cho biết dây này nối tới gì, nên bạn hãy chọn.").textCase(nil) }
                } footer: {
                    Text(hint)
                }
            }
            .navigationTitle(gadget.id == 0 ? "Thêm thiết bị" : "Sửa thiết bị").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { SaveButton(busy: busy, action: save).disabled(name.trimmingCharacters(in: .whitespaces).isEmpty) } }
            .cancels(gadget.id == 0 ? !name.isEmpty : name != gadget.name, busy: busy)
            .errorAlert($error)
        }
        .onAppear {
            if gadget.id != 0, !typed { name = gadget.name }
            if gadget.kind.isEmpty { gadget.kind = "light" }
            typed = true
        }
    }

    private var hint: LocalizedStringKey {
        switch gadget.kind {
        case "curtain": "Người vận hành mở đóng được, Tự động hoá cũng vậy."
        case "siren": "Tự tắt sau nhiều nhất 5 phút."
        case "lock": "Chỉ quản trị viên bấm được. Lời nhắc không bao giờ tự mở khoá."
        default: "Người vận hành bấm được, lời nhắc tự bật được."
        }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            var next = gadget
            next.name = name.trimmingCharacters(in: .whitespaces)
            do {
                try await api.perform(next.id == 0 ? "POST" : "PUT", next.id == 0 ? "/api/gadgets" : "/api/gadgets/\(next.id)", next)
                await done()
                dismiss()
            } catch { self.error = error }
        }
    }
}

/// In a reminder: what it switches on besides telling the family.
struct SwitchingRows: View {
    @Binding var watch: Watch
    var gadgets: [Gadget]

    var body: some View {
        let usable = gadgets.filter { $0.kind == "light" || $0.kind == "siren" }
        if !usable.isEmpty {
            let first = watch.switches?.first, gadget = usable.first { $0.id == first?.gadget }
            Section {
                Picker("Bật thêm", selection: Binding(get: { gadget?.id ?? 0 }, set: { id in
                    watch.switches = id == 0 ? [] : [.init(gadget: id, seconds: 60)] + (watch.switches ?? []).dropFirst()
                })) {
                    Text("Không bật gì").tag(0)
                    ForEach(usable) { Text($0.name).tag($0.id) }
                }
                if let gadget, let first {
                    Picker("Rồi tắt sau", selection: Binding(get: { first.seconds }, set: { watch.switches?[0].seconds = $0 })) {
                        ForEach(Set([30, 60, 300, 900, 3600].filter { gadget.kind != "siren" || $0 <= 300 } + [first.seconds]).sorted(), id: \.self) { Text(length($0)).tag($0) }
                    }
                }
            }
        }
    }
}

// MARK: - Rules for every home

struct HomeRulesView: View {
    let api: API
    @State private var homes: Homes?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let homes, let rules = homes.rules {
                Section { NavigationLink { RulesForm(api: api, title: tr("Quy tắc chung"), path: "/api/homes/rules", next: rules, own: false) { await load() } } label: { Label("Quy tắc chung", systemImage: "checkmark.shield") } }
                    footer: { Text("Đặt một lần, mọi nhà từ xa đều theo, kể cả nhà thêm sau này.") }
                Section("Từng nhà") {
                    ForEach(homes.homes.filter { $0.id != 0 }) { home in
                        if let rules = home.rules {
                            NavigationLink { RulesForm(api: api, title: home.name, path: "/api/homes/\(home.id)/rules", next: rules, own: home.own) { await load() } } label: {
                                LabeledContent(home.name, value: home.own ? tr("Quy tắc riêng") : tr("Theo quy tắc chung"))
                            }
                        }
                    }
                    if !homes.homes.contains(where: { $0.id != 0 }) { Text("Chưa có nhà nào khác. Khi bạn nối thêm nhà, nhà đó hiện ở đây.").foregroundStyle(Color.muted) }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Quy tắc").navigationBarTitleDisplayMode(.inline).tip("rules")
        .task { await load() }
        .errorAlert($error)
    }

    private func load() async {
        do { homes = try await api.get("/api/homes") } catch where !error.isCancellation { self.error = error } catch {}
    }
}

private struct RulesForm: View {
    let api: API
    var title: String
    var path: String
    @State var next: Homes.Rules
    var own: Bool
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var original: Homes.Rules?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section("Khi cả nhà mất kết nối") {
                Toggle("Báo cho gia đình", isOn: $next.tellLost)
                Picker("Báo sau khi mất", selection: $next.lostMinutes) { ForEach(Set([2, 5, 15, 60, next.lostMinutes]).sorted(), id: \.self) { Text(length($0 * 60)).tag($0) } }
            }
            Section {
                Toggle(isOn: $next.keep) {
                    Text("Spoke tự làm việc")
                    Text("Spoke nghe camera ở đó, giữ lại sự kiện, và bật đèn, còi theo Tự động hoá. Có mạng lại thì gửi bù về đây.").font(.subheadline).foregroundStyle(Color.muted)
                }
                Picker("Giữ tại Spoke", selection: $next.days) { ForEach(Set([3, 7, 14, 30, next.days]).sorted(), id: \.self) { Text("\($0) ngày").tag($0) } }
                notice("person", "Người")
                notice("vehicle", "Xe")
                notice("pet", "Vật nuôi")
                notice("motion", "Chuyển động")
            } header: { TipHeader("Khi mất mạng", "alone") } footer: {
                Text("Khi bật, Spoke giữ tài khoản của các camera ở đó, đã mã hoá. Nếu Spoke bị lấy mất, hãy đổi mật khẩu các camera ấy.")
            }
            Section {
                GoButton(title: "Lưu quy tắc", busy: busy) { run { try await api.perform("PUT", path, next) } }.disabled(busy || next.kinds.isEmpty)
                if own { Button("Theo quy tắc chung") { run { try await api.perform("DELETE", path) } }.disabled(busy) }
            }
        }
        .navigationTitle(title).navigationBarTitleDisplayMode(.inline)
        .keepsTyped(original != nil && next != original)
        .onAppear { original = original ?? next }
        .errorAlert($error)
    }

    private func notice(_ kind: String, _ title: LocalizedStringKey) -> some View {
        Toggle(title, isOn: Binding(get: { next.kinds.contains(kind) }, set: { on in if on { next.kinds.append(kind) } else { next.kinds.removeAll { $0 == kind } } }))
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await work()
                original = next
                await done()
                dismiss()
            } catch { self.error = error }
        }
    }
}
