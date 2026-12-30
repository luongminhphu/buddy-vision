import SwiftUI

// An toàn cho bé: where the cameras last saw a child, the way through the day, and what the parents want to hear about.
// It never says that a child is safe, only what was seen and when. The same as server/web/children.js.

nonisolated struct Sighting: Codable, Identifiable {
    var id: Int
    var cameraId, cameraName: String
    var at, until: Int
    var sure: Bool // else it may be another child
    var with: String // "" for nobody, known, stranger or unclear
    var held: Bool // carried or led by the hand
    var adult: String
    var picture: Bool // kept for a day

    private var known: String { adult.isEmpty ? tr("người quen") : adult } // the name may have been deleted since
    var company: String {
        switch with {
        case "known": held ? tr("\(known) đang bế hoặc dắt") : tr("cùng \(known)")
        case "stranger": held ? tr("người chưa nhận ra đang bế hoặc dắt") : tr("cạnh người chưa nhận ra")
        case "unclear": held ? tr("có người bế hoặc dắt, không rõ là ai") : tr("có người lớn ở gần")
        default: tr("không thấy người lớn")
        }
    }
    var odd: Bool { with == "stranger" || with == "unclear" && held }
    var span: String { until - at < 60 ? clock(until) : "\(clock(at)) – \(clock(until))" }
}

nonisolated struct Child: Codable, Identifiable, Equatable {
    nonisolated struct Blind: Codable {
        var cameraId, why: String
        var reason: String { why == "private" ? tr("đang che riêng tư") : why == "offline" ? tr("mất kết nối") : why == "failed" ? tr("không báo sự kiện") : tr("không có tính năng báo sự kiện") }
    }
    var id = 0 // of the known person; 0 for a new one
    var name = ""
    var note = "" // how the AI tells this child from others
    var enabled = true
    var cameras: [String: String] = [:] // the role of each camera
    var unseenMinutes = 60 // 0: don't tell
    var seenFrom = "07:00"
    var seenTo = "20:00"
    var sleepFrom = "21:00" // both empty: don't tell
    var sleepTo = "06:00"
    var last: Sighting?
    var path: [Sighting]? // today
    var blind: [Blind]?
    func blindness(_ cameras: [Camera]) -> String { tr("Không theo dõi được ở: \((blind ?? []).map { b in "\(cameras.first { $0.id == b.cameraId }?.name ?? b.cameraId) (\(b.reason))" }.joined(separator: ", "))") }
    var home: [WayHome]? // the flows that wait for this child to come home
    var agreed: Bool? // sent when watching begins

    static let roles = ["inside", "avoid", "bedroom"]
    static func label(_ role: String) -> String { role == "avoid" ? tr("Khu vực cần tránh") : role == "bedroom" ? tr("Phòng ngủ của bé") : tr("Theo dõi") }

    /// What can be changed.
    static func == (a: Child, b: Child) -> Bool {
        (a.id, a.name, a.note, a.enabled, a.unseenMinutes) == (b.id, b.name, b.note, b.enabled, b.unseenMinutes) && a.cameras == b.cameras
            && (a.seenFrom, a.seenTo, a.sleepFrom, a.sleepTo) == (b.seenFrom, b.seenTo, b.sleepFrom, b.sleepTo)
    }

    static func new(_ cameras: [Camera]) -> Child { Child(cameras: Dictionary(uniqueKeysWithValues: cameras.compactMap { c in guess(c).map { (c.id, $0) } }), unseenMinutes: 0, seenFrom: "", seenTo: "", sleepFrom: "", sleepTo: "") }

    /// A first choice by the camera's name. Bedrooms and bathrooms stay out until a parent picks them.
    static func guess(_ camera: Camera) -> String? {
        let plain = camera.name.lowercased().replacingOccurrences(of: "đ", with: "d").folding(options: .diacriticInsensitive, locale: nil)
        let said = " " + plain.split { !("a" ... "z").contains($0) }.joined(separator: " ") + " "
        func any(_ words: String...) -> Bool { words.contains { said.contains(" \($0) ") } }
        if camera.events == "none" || any("ngu", "bedroom", "tam", "wc", "toilet", "bathroom") { return nil }
        if any("cong", "cua", "bep", "cau thang", "ban cong", "ho boi", "san thuong", "gate", "door", "entrance", "kitchen", "stairs", "balcony", "pool") { return "avoid" }
        return camera.environment == "indoor" ? "inside" : nil
    }
}

nonisolated struct Children: Codable {
    nonisolated struct Adult: Codable, Identifiable { var id: Int; var name: String; var today: Bool } // today: has a picture to compare clothes with
    var children: [Child] = []
    var adults: [Adult] = []
    var problem = "" // why nobody is looking
    var looks = 0
    var maxLooks = 0

    var on: Bool { children.contains { $0.enabled } }

    /// A sighting counts as now for two minutes; the server looks every 30 seconds while a child is in view.
    func isHere(_ child: Child, _ now: Date) -> Bool {
        guard child.enabled, problem.isEmpty, let last = child.last, last.sure, child.blind?.contains(where: { $0.cameraId == last.cameraId }) != true else { return false }
        return Int(now.timeIntervalSince1970) - last.until < 120
    }

    /// One line for the first screen.
    func line(_ child: Child, _ now: Date) -> (mark: Mark, text: String) {
        if !child.enabled { return (.quiet, tr("\(child.name): đang tắt theo dõi")) }
        if !problem.isEmpty { return (.bad, tr("\(child.name): app không theo dõi được lúc này")) }
        guard let last = child.last else { return (.quiet, tr("\(child.name): chưa thấy lần nào")) }
        return isHere(child, now) ? (.good, tr("\(child.name) đang ở \(last.cameraName)")) : (.quiet, tr("\(child.name): không rõ đang ở đâu, lần cuối ở \(last.cameraName) \(when(last.until))"))
    }

    var trouble: String {
        switch problem {
        case "no_ai": tr("Dịch vụ AI đang tắt, nên app không theo dõi được bé.")
        case "consent": tr("Chưa quản trị viên nào cho phép gửi hình tới dịch vụ AI, nên app không theo dõi được bé.")
        case "spent": tr("Đã hết số lần nhìn trong ngày. App theo dõi lại từ 0 giờ.")
        default: tr("Dịch vụ AI không trả lời, nên app không theo dõi được bé lúc này.")
        }
    }
}

/// On the first screen: where each child is, and the way to the page.
struct ChildrenStrip: View {
    let api: API
    var kids: Children

    var body: some View {
        NavigationLink { ChildrenView(api: api) } label: {
            HStack(spacing: 12) {
                Image(systemName: "figure.child").foregroundStyle(Color.alert).accessibilityHidden(true)
                // "Is at" must grow old even while the server can't be reached.
                TimelineView(.periodic(from: .now, by: 10)) { time in
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(kids.children) { child in
                            let line = kids.line(child, time.date)
                            Lamp(mark: line.mark, text: line.text)
                        }
                    }
                }
                .multilineTextAlignment(.leading)
                Spacer()
                Image(systemName: "chevron.right").font(.caption.weight(.semibold)).foregroundStyle(Color.muted).accessibilityHidden(true)
            }
            .padding(16).frame(maxWidth: .infinity).background(Color.card, in: .rect(cornerRadius: 18)).contentShape(.rect)
        }
        .buttonStyle(.plain).padding(.horizontal).accessibilityIdentifier("children")
    }
}

// MARK: - The page for every day

struct ChildrenView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var kids: Children?
    @State private var cameras: [Camera] = []
    @State private var alerts: [HouseAlert] = []
    @State private var now = Date()
    @State private var opened: Camera?
    @State private var showing: Shown?
    @State private var adding = false
    @State private var skipping: Skippable?
    @State private var error: Error?

    private struct Shown: Identifiable { var child: Child; var sighting: Sighting; var id: Int { sighting.id } }

    var body: some View {
        SoftForm {
            if let kids {
                ForEach(alerts) { alert in
                    AlertCard(alert: alert, open: { opened = cameras.first { $0.id == alert.cameraId } }, take: { await take(alert, $0) })
                        .listRowInsets(EdgeInsets()).listRowBackground(Color.clear)
                }
                if kids.children.isEmpty { empty } else {
                    if !kids.problem.isEmpty, kids.on {
                        Section {
                            Warning(text: kids.trouble)
                            if session.role == .admin, kids.problem != "spent" { NavigationLink("Mở Dịch vụ AI") { SettingsPage(api: api, now: .ai) } }
                        }
                    }
                    ForEach(kids.children) { section($0, kids) }
                    let unknown = kids.adults.filter { !$0.today }.map(\.name).joined(separator: ", ")
                    Section {
                        if session.role == .admin { NavigationLink("Thiết lập") { SettingsPage(api: api, now: .children) } }
                    } footer: {
                        VStack(alignment: .leading, spacing: 8) {
                            if session.role != .viewer, kids.on, !unknown.isEmpty { Text("Hôm nay chưa nhận ra được: \(unknown). App nhận người theo quần áo trong ngày, nên khi họ ở cạnh bé lần đầu, hãy mở ảnh và bấm tên.") }
                            Text("Camera có góc khuất và AI có thể nhầm. Tính năng này hỗ trợ bạn, không thay người trông bé.")
                        }
                    }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("An toàn cho bé").navigationBarTitleDisplayMode(.inline).tip("children")
        .navigationDestination(item: $opened) { CameraView(api: api, camera: $0) }
        .sheet(item: $showing, onDismiss: { Task { await load() } }) { shown in
            SightingView(api: api, child: shown.child, sighting: shown.sighting, adults: kids?.adults ?? []) { opened = cameras.first { $0.id == shown.sighting.cameraId } }
        }
        .sheet(item: $skipping, onDismiss: { Task { await load() } }) { SkipView(api: api, flow: $0) }
        .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { ChildForm(api: api, cameras: cameras, child: .new(cameras), taken: []) }
        .refreshable { await load() }
        .task {
            repeat { await load() } while (try? await Task.sleep(for: .seconds(10))) != nil
        }
        .errorAlert($error)
    }

    private var empty: some View {
        ContentUnavailableView {
            Label("Chưa theo dõi bé nào", systemImage: "figure.child")
        } description: {
            Text(session.role == .admin ? "Tả bé vài chữ và chọn camera. App báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không thấy." : "Quản trị viên chưa thiết lập.")
        } actions: {
            if session.role == .admin { Button("Thêm bé") { adding = true }.prominent() }
        }
    }

    private func section(_ child: Child, _ kids: Children) -> some View {
        let here = kids.isHere(child, now), path = child.path ?? [], blind = child.blind ?? []
        return Section {
            VStack(alignment: .leading, spacing: 4) {
                Text("Bé đang ở đâu").font(.subheadline).foregroundStyle(Color.muted)
                Text(!child.enabled ? tr("Đang tắt theo dõi") : here ? child.last?.cameraName ?? "" : child.last != nil ? tr("Không biết") : tr("Chưa thấy lần nào")).font(.title2.bold())
                if let last = child.last {
                    Text(here ? tr("Thấy \(when(last.until)), \(last.company)") : tr("Lần cuối ở \(last.cameraName), \(when(last.until)), \(last.company)"))
                        .font(.subheadline).foregroundStyle(last.odd ? Color.alertText : Color.muted)
                }
            }
            .accessibilityElement(children: .combine)
            if child.enabled, !blind.isEmpty {
                Warning(text: child.blindness(cameras))
            }
            ForEach(child.home ?? []) { way in WayHomeRow(way: way) { skipping = Skippable(id: way.id, name: way.name, skips: way.skips) } }
            Text("Hành trình hôm nay").font(.headline).accessibilityAddTraits(.isHeader)
            ForEach(path) { one in
                Button { showing = Shown(child: child, sighting: one) } label: { row(one, avoid: child.cameras[one.cameraId] == "avoid") }.buttonStyle(.plain).accessibilityHint("Xem ảnh lúc đó")
            }
            if path.isEmpty { Text("Hôm nay chưa camera nào thấy bé.").foregroundStyle(Color.muted) }
        } header: { Text(child.name) }
    }

    private func row(_ one: Sighting, avoid: Bool) -> some View {
        HStack(spacing: 12) {
            SightingPicture(api: api, sighting: one).frame(width: 80, height: 45).clipShape(.rect(cornerRadius: 8))
            VStack(alignment: .leading) {
                Text(one.cameraName).font(.headline)
                Text((one.sure ? "" : tr("Chưa chắc là bé") + ", ") + one.company).font(.subheadline).foregroundStyle(one.odd || avoid && one.with != "known" ? Color.alertText : Color.muted)
            }
            Spacer()
            Text(one.span).font(.subheadline).foregroundStyle(Color.muted).multilineTextAlignment(.trailing)
        }
        .contentShape(.rect).accessibilityElement(children: .combine)
    }

    private func take(_ alert: HouseAlert, _ mine: Bool) async {
        do { try await api.perform(mine ? "POST" : "DELETE", "/api/alerts/\(alert.id)/take") } catch where !error.isCancellation { self.error = error } catch {}
        await load()
    }

    /// What is shown stays when the server can't be reached, and "is at" turns into "not known" after two minutes.
    private func load() async {
        cameras = (try? await api.get("/api/cameras")) ?? cameras
        if let all: [HouseAlert] = try? await api.get("/api/alerts") { let open = all.filter { $0.endedAt == 0 && $0.aboutChild }; alerts = open.filter(\.takenBy.isEmpty) + open.filter { !$0.takenBy.isEmpty } }
        kids = (try? await api.get("/api/children")) ?? kids
        now = Date()
    }
}

private struct Warning: View {
    var text: String
    var body: some View { Label { Text(text) } icon: { Image(systemName: "exclamationmark.triangle").foregroundStyle(Color.alert).accessibilityHidden(true) } }
}

private struct SightingPicture: View {
    let api: API
    var sighting: Sighting
    @State private var image: UIImage?

    var body: some View {
        Color(.tertiarySystemFill)
            .overlay { if let image { Image(uiImage: image).resizable().scaledToFill() } else { Image(systemName: "figure.child").foregroundStyle(.tint) } }
            .clipped().accessibilityHidden(true)
            .task(id: "\(sighting.id)-\(sighting.until)") { // a longer stay brings a newer picture
                guard sighting.picture, let data = try? await api.data("GET", "/api/sightings/\(sighting.id)/picture") else { return }
                image = UIImage(data: data)
            }
    }
}

/// Who is this? The answer also shows the AI what that person wears today.
private struct SightingView: View {
    let api: API
    var child: Child
    var sighting: Sighting
    var adults: [Children.Adult]
    var watch: () -> Void
    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var busy = false
    @State private var error: Error?

    private nonisolated struct Told: Encodable { var what: String; var subjectId = 0 }

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    if sighting.picture { SightingPicture(api: api, sighting: sighting).aspectRatio(16 / 9, contentMode: .fit).listRowInsets(EdgeInsets()) } else { Text("Ảnh chỉ giữ 1 ngày.").foregroundStyle(Color.muted) }
                    Text(verbatim: "\(sighting.sure ? "" : tr("Chưa chắc là bé") + ". ")\(sighting.span), \(sighting.company).").foregroundStyle(sighting.odd ? Color.alertText : Color.primary)
                    Button("Xem trực tiếp", systemImage: "web.camera") { dismiss(); watch() }
                }
                if session.role != .viewer, sighting.picture {
                    Section("Đây có phải bé không?") {
                        Button("Đúng là \(child.name)", systemImage: "checkmark") { say(Told(what: "child", subjectId: 0)) }
                        Button("Không phải bé", systemImage: "xmark") { say(Told(what: "mistake")) }
                    }
                    if !sighting.with.isEmpty {
                        Section("Ai đang ở cạnh bé?") {
                            ForEach(adults) { adult in Button(adult.name, systemImage: "person") { say(Told(what: "adult", subjectId: adult.id)) } }
                            HStack {
                                TextField("Người khác", text: $name)
                                Button("Thêm người", action: add).buttonStyle(.bordered).disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
                            }
                        }
                    }
                }
            }
            .disabled(busy)
            .navigationTitle("\(child.name) ở \(sighting.cameraName)").navigationBarTitleDisplayMode(.inline).tip("child-people")
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Đóng") { dismiss() } } }
            .errorAlert($error)
        }
    }

    private func say(_ told: Told) { run { try await api.perform("POST", "/api/sightings/\(sighting.id)", told) } }

    private func add() {
        run {
            let known: Subject = try await api.send("POST", "/api/subjects", Subject(kind: "person", name: name.trimmingCharacters(in: .whitespaces)))
            try await api.perform("POST", "/api/sightings/\(sighting.id)", Told(what: "adult", subjectId: known.id))
        }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work(); dismiss() } catch { self.error = error }
        }
    }
}

// MARK: - Settings

private let agreement: LocalizedStringKey = "Tôi là cha mẹ hoặc người giám hộ của bé. Tôi đồng ý gửi ảnh từ các camera đã chọn, trong đó có bé và người ở cạnh, tới dịch vụ AI mỗi khi có chuyển động."

struct ChildSettingsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var kids: Children?
    @State private var cameras: [Camera] = []
    @State private var editing: Child?
    @State private var removing: Child?
    @State private var starting: Child?
    @State private var error: Error?

    var body: some View {
        SoftForm {
            if let kids {
                Section {
                    if session.ai.isEmpty {
                        Text("Cần dịch vụ AI để nhận ra bé.")
                        NavigationLink("Mở Dịch vụ AI") { SettingsPage(api: api, now: .ai) }
                    } else if cameras.isEmpty { Text("Hãy thêm camera trước.") } else {
                        ForEach(kids.children) { row($0) }
                        Button("Thêm bé", systemImage: "plus") { editing = .new(cameras) }
                        if !kids.children.isEmpty {
                            Lamp(mark: !kids.on ? .quiet : kids.problem.isEmpty ? .good : .bad, text: !kids.on ? tr("Đang tắt") : kids.problem.isEmpty ? tr("Đang theo dõi") : kids.trouble)
                            LabeledContent("Số lần AI đã nhìn hôm nay", value: tr("\(String(kids.looks)) trên tối đa \(String(kids.maxLooks))"))
                            NavigationLink("Xem bé") { ChildrenView(api: api) }
                        }
                    }
                } footer: {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("Báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không camera nào thấy.")
                        Text("Mỗi lần nhìn gửi ảnh tới dịch vụ AI và tính vào chi phí AI của bạn. Ảnh giữ trên máy chủ 1 ngày, nơi bé đã ở giữ 7 ngày.")
                    }
                }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("An toàn cho bé").navigationBarTitleDisplayMode(.inline).tip("children")
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { ChildForm(api: api, cameras: cameras, child: $0, taken: kids?.children.map(\.id) ?? []) }
        .confirmationDialog("Xoá theo dõi \(removing?.name ?? "")?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), titleVisibility: .visible, presenting: removing) { child in
            Button("Xoá", role: .destructive) { run { try await api.perform("DELETE", "/api/children/\(child.id)") } }
        } message: { _ in Text("Lịch sử bé đã ở đâu và ảnh của bé trong mục này cũng bị xoá.") }
        .alert("Theo dõi \(starting?.name ?? "")?", isPresented: Binding(get: { starting != nil }, set: { if !$0 { starting = nil } }), presenting: starting) { child in
            Button("Tôi đồng ý bật") { turn(child, on: true) }
            Button("Huỷ", role: .cancel) {}
        } message: { _ in Text(agreement) }
        .task { await load() }
        .errorAlert($error)
    }

    private func row(_ child: Child) -> some View {
        HStack {
            Image(systemName: "figure.child").foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading) {
                Text(child.name).font(.headline)
                Text(child.enabled ? summary(child) : tr("Đang tắt")).font(.subheadline).foregroundStyle(Color.muted).fixedSize(horizontal: false, vertical: true)
                if child.enabled, child.blind?.isEmpty == false { Warning(text: child.blindness(cameras)).font(.subheadline) }
            }
            Spacer()
            Menu {
                Button("Sửa", systemImage: "pencil") { editing = child }
                Button(child.enabled ? "Tạm tắt" : "Bật lại", systemImage: child.enabled ? "pause" : "play") { if child.enabled { turn(child, on: false) } else { starting = child } }
                Button("Xoá", systemImage: "trash", role: .destructive) { removing = child }
            } label: { Label("Tuỳ chọn cho \(child.name)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44) }
        }
    }

    private func summary(_ child: Child) -> String {
        let minutes = child.unseenMinutes, avoid = child.cameras.values.count { $0 == "avoid" }
        return [tr("\(child.cameras.count) camera, \(String(avoid)) khu vực cần tránh"), minutes > 0 ? tr("không thấy quá \(minutes) phút") : nil, child.sleepFrom.isEmpty ? nil : tr("giờ ngủ \(child.sleepFrom) đến \(child.sleepTo)")]
            .compactMap(\.self).joined(separator: ", ")
    }

    private func turn(_ child: Child, on: Bool) {
        var next = child
        (next.enabled, next.agreed) = (on, on)
        run { try await api.perform("POST", "/api/children", next) }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        Task {
            do { try await work() } catch { self.error = error }
            await load()
        }
    }

    private func load() async {
        do {
            cameras = session.layout.sorted(try await api.get("/api/cameras"))
            kids = try await api.get("/api/children")
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

struct ChildForm: View {
    let api: API
    var cameras: [Camera]
    @State var child: Child
    var taken: [Int] // already watched
    @Environment(\.dismiss) private var dismiss
    @State private var original: Child?
    @State private var people: [Subject] = []
    @State private var agreed = false
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        let new = !taken.contains(original?.id ?? child.id)
        NavigationStack {
            SoftForm {
                Section {
                    if new, !people.isEmpty {
                        Picker("Bé là", selection: $child.id) {
                            Text("Thêm tên mới").tag(0)
                            ForEach(people) { Text($0.name).tag($0.id) }
                        }
                    }
                    LabeledContent("Tên bé") { TextField("Bi", text: $child.name).multilineTextAlignment(.trailing) }
                    VStack(alignment: .leading) {
                        Text("Bé trông thế nào")
                        TextField("3 tuổi, cao ngang bàn ăn, tóc ngắn", text: $child.note, axis: .vertical)
                    }
                } footer: { Text("Tuổi, chiều cao, tóc. An toàn cho bé không so khuôn mặt.") }
                Section {
                    ForEach(cameras) { camera in
                        let deaf = camera.events == "none" && child.cameras[camera.id] == nil
                        Picker(selection: Binding(get: { child.cameras[camera.id] ?? "" }, set: { child.cameras[camera.id] = $0.isEmpty ? nil : $0 })) {
                            Text("Không dùng").tag("")
                            ForEach(Child.roles, id: \.self) { Text(Child.label($0)).tag($0) }
                        } label: {
                            Text(camera.name)
                            if camera.events == "none" { Text("Không báo chuyển động, nên không dùng được") }
                        }
                        .disabled(deaf)
                    }
                } header: { Text("Camera") } footer: { Text("Khu vực cần tránh: báo ngay khi bé tới đó một mình, như cửa ra ngoài, bếp, cầu thang.") }
                Section {
                    Picker("Báo khi không camera nào thấy bé quá", selection: $child.unseenMinutes) {
                        Text("Không báo").tag(0)
                        ForEach(Array(Set([15, 30, 60, 120, 240, original?.unseenMinutes ?? 60]).subtracting([0])).sorted(), id: \.self) { Text(length($0 * 60)).tag($0) }
                    }
                    .onChange(of: child.unseenMinutes) { if child.unseenMinutes > 0, child.seenFrom.isEmpty { (child.seenFrom, child.seenTo) = ("07:00", "20:00") } }
                    if child.unseenMinutes > 0 { hours($child.seenFrom, $child.seenTo) }
                    Toggle("Báo khi bé rời phòng trong giờ ngủ", isOn: Binding(get: { !child.sleepFrom.isEmpty }, set: { (child.sleepFrom, child.sleepTo) = $0 ? ("21:00", "06:00") : ("", "") }))
                    if !child.sleepFrom.isEmpty { hours($child.sleepFrom, $child.sleepTo) }
                }
                Section {
                    if new { Toggle(isOn: $agreed) { Text(agreement).font(.subheadline) } }
                    GoButton(title: new ? "Bắt đầu theo dõi" : "Lưu", busy: busy) { save(new) }.disabled(busy || blank || child.cameras.isEmpty || new && !agreed)
                } footer: {
                    if blank { Text("Hãy nhập tên và tả bé ở trên.") } else if child.cameras.isEmpty { Text("Hãy chọn ít nhất một camera ở trên.") }
                }
            }
            .navigationTitle(new ? tr("Thêm bé") : tr("Sửa theo dõi \(child.name)")).navigationBarTitleDisplayMode(.inline)
            .cancels(original != nil && child != original, busy: busy)
            .onChange(of: child.id) {
                let known = people.first { $0.id == child.id }
                (child.name, child.note) = (known?.name ?? "", known?.note ?? "")
            }
            .errorAlert($error)
        }
        .onAppear { original = original ?? child }
        .task {
            guard new, let all: [Subject] = try? await api.get("/api/subjects") else { return }
            people = all.filter { $0.kind == "person" && !taken.contains($0.id) }
        }
    }

    private var blank: Bool { [child.name, child.note].contains { $0.trimmingCharacters(in: .whitespaces).isEmpty } }

    @ViewBuilder
    private func hours(_ from: Binding<String>, _ to: Binding<String>) -> some View {
        DatePicker("Từ", selection: wallTime(from), displayedComponents: .hourAndMinute)
        DatePicker("Đến", selection: wallTime(to), displayedComponents: .hourAndMinute)
    }

    private func save(_ new: Bool) {
        busy = true
        var next = child
        next.agreed = new
        Task {
            defer { busy = false }
            do { try await api.perform("POST", "/api/children", next); dismiss() } catch { self.error = error }
        }
    }
}
