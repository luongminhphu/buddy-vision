import SwiftUI

struct HomeView: View {
    let api: API
    var openTab: (String) -> Void
    @Environment(Session.self) private var session
    @State private var arranging = false
    @State private var map: HouseMap?
    @State private var cameras: [Camera] = []
    @State private var events: [CameraEvent] = []
    @State private var questions = Questions(enabled: true, questions: [])
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var alerts: [HouseAlert] = []
    @State private var news = HomesNews()
    @State private var now = Date()
    @State private var refreshed = Date()
    @State private var offline = false
    @State private var opened: Camera?
    @State private var kids = Children()
    @State private var flows: [Flow.Pinned] = [] // those an admin put here
    @State private var following = false // the page about the children
    @State private var beside: Camera? // where a walk began
    @State private var editing = false
    @State private var draft = HouseMap() // while the map is edited
    @State private var picked: String? // the camera that is being placed
    @State private var asking = false
    @State private var turning = false
    @State private var floor = 0 // the scan that is shown alone; 0 for the whole home
    @State private var moment: CameraEvent?
    @State private var replay: Replaying?
    @Environment(\.accessibilityVoiceOverEnabled) private var speaking
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 20) { // 20 between cards, 12 inside one, as on the web
                    if !alone {
                        status
                        AlertsOffer(api: api)
                        ForEach(alerts) { alert in
                            AlertCard(alert: alert, open: {
                                beside = cameras.first { $0.id == alert.fromCameraId }
                                opened = cameras.first { $0.id == alert.cameraId }
                            }, take: { await take(alert, $0) }, child: alert.aboutChild ? { following = true } : nil).padding(.horizontal)
                        }
                        if !kids.children.isEmpty { ChildrenStrip(api: api, kids: kids) }
                        if !flows.isEmpty { FlowsStrip(api: api, flows: flows) }
                        if news.worth(session.role) { HomesStrip(api: api, news: news) }
                    }
                    // The map grows and is edited where it stands: a second 3D view on another screen stays empty or stops.
                    ForEach(session.layout.shownHome.filter { !alone || $0 == "map" }, id: \.self) { section($0) }
                    if !alone { Button("Sắp xếp", systemImage: "arrow.up.arrow.down") { arranging = true }.buttonStyle(.bordered) }
                }
                .padding(.bottom, 24)
            }
            .scrollDisabled(alone) // a finger turns the home
            .background(Color.page)
            .navigationTitle("Nhà")
            .toolbarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { LogoView(own: session.layout.logo, size: 34) }.sharedBackgroundVisibility(.hidden)
                ToolbarItem { ThemeButton() }
            }
            .sheet(isPresented: $arranging) { NavigationStack { ArrangeView(api: api).toolbar { Button("Xong") { arranging = false } } } }
            .navigationDestination(item: $opened) { CameraView(api: api, camera: $0, others: beside.map { [$0] } ?? []) }
            .navigationDestination(isPresented: $following) { ChildrenView(api: api) }
            .onChange(of: opened) { if opened == nil { beside = nil } }
            .sheet(isPresented: $asking, onDismiss: { Task { await load() } }) { AskView(api: api, cameras: cameras, saved: questions.questions) }
            .sheet(isPresented: $editing) {
                // shortcut: on a phone held sideways iOS makes this sheet cover the map, place it beside the map if people edit that way
                MapEditor(api: api, map: $draft, selected: $picked, cameras: cameras) { map = $0 }
                    .presentationDetents([.medium, .large]).presentationBackgroundInteraction(.enabled(upThrough: .medium)).interactiveDismissDisabled()
            }
            .sheet(item: $moment) { event in EventDetail(api: api, events: events, event: event, watch: { id in opened = cameras.first { $0.id == id } }) }
            .task {
                await load()
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(5))
                    await loadEvents()
                }
            }
            .task {
                repeat {
                    news = await news.loaded(api)
                    flows = (try? await api.get("/api/menu")) ?? flows // an older server has none
                } while (try? await Task.sleep(for: .seconds(60))) != nil
            }
            .replays($replay, api: api) { opened = $0 }
            .errorAlert($error)
        }
    }

    @ViewBuilder
    private func section(_ name: String) -> some View {
        switch name {
        case "map":
            if !editing, map?.isEmpty == true { emptyMap } else {
                Group {
                    if let map = editing ? draft : map {
                        house(map)
                    } else if offline {
                        ContentUnavailableView {
                            Label("Chưa tải được bản đồ", systemImage: "wifi.slash")
                        } actions: {
                            Button("Thử lại") { Task { await load() } }.prominent()
                        }
                    } else {
                        ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
                .containerRelativeFrame(.vertical) { height, _ in max(320, height * (editing ? 0.46 : turning ? 0.8 : 0.44)) }
                .background { SoftDiamonds() }
                .background(Color.card)
                .clipShape(.rect(cornerRadius: 24))
                .padding(.horizontal)
            }
            if map?.isEmpty == false, !editing {
                HStack(alignment: .top) {
                    VStack(alignment: .leading, spacing: 6) { legend }.font(.caption).foregroundStyle(Color.muted)
                    Spacer()
                    if session.role == .admin { Button("Sửa bản đồ", action: edit).buttonStyle(.bordered).controlSize(.large) }
                }
                .padding(.horizontal).padding(.top, -8)
            }
        case "assistant":
            if questions.enabled { answers } else if session.role == .admin {
                VStack(alignment: .leading, spacing: 12) {
                    Label("Trợ lý nhà", systemImage: "bubble.left.and.text.bubble.right").font(.headline)
                    Text("Đang tắt. Bật được trong Cài đặt.").foregroundStyle(Color.muted)
                    Button("Mở Cài đặt") { openTab("settings") }.buttonStyle(.bordered)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(16)
                .background(Color.card, in: .rect(cornerRadius: 18))
                .padding(.horizontal)
            }
        case "cameras":
            if !cameras.isEmpty {
                VStack(alignment: .leading, spacing: 12) {
                    heading(tr("Camera"), tip: "cameras", opens: "cameras")
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 160), spacing: 12)], spacing: 16) { // all of them at a glance
                        ForEach(session.layout.sorted(cameras)) { camera in
                            Button { opened = camera } label: {
                                VStack(alignment: .leading, spacing: 6) {
                                    Snapshot(api: api, camera: camera, refreshed: refreshed)
                                    CameraCaption(camera: camera, event: active.first { $0.cameraId == camera.id })
                                }
                                .frame(maxHeight: .infinity, alignment: .top)
                            }
                            .buttonStyle(.plain)
                            .overlay(alignment: .top) { // on the picture, away from the clock most cameras write on top
                                if session.role != .viewer { Color.clear.aspectRatio(16 / 9, contentMode: .fit).overlay(alignment: .bottomTrailing) { Eye(api: api, camera: camera) { cover in if let i = cameras.firstIndex(where: { $0.id == camera.id }) { cameras[i].private = cover } }.padding(4) } }
                            }
                            .contextMenu { Button("Xem lại", systemImage: "clock.arrow.circlepath") { replay = Replaying(camera: camera) } }
                        }
                    }
                    .padding(.horizontal)
                }
            }
        default:
            VStack(alignment: .leading, spacing: 12) {
                heading(tr("Vừa xảy ra"), tip: "recent", opens: "events")
                VStack(spacing: 0) {
                    ForEach(events.grouped.prefix(4), id: \.[0].id) { group in
                        EventRow(api: api, group: group) { moment = $0 }.padding(.vertical, 8)
                    }
                    if events.isEmpty { Text("Chưa có sự kiện nào.").foregroundStyle(Color.muted).frame(minHeight: 48) }
                }
                .padding(.horizontal, 16)
                .background(Color.card, in: .rect(cornerRadius: 18))
                .padding(.horizontal)
            }
        }
    }

    @ViewBuilder
    private var legend: some View {
        if turning { Text("Kéo để xoay, chụm để phóng. Chạm vào camera để xem.") } else {
            Label { Text("Vùng camera nhìn thấy") } icon: { Image(systemName: "circle.fill").foregroundStyle(.tint) }
            Label { Text("Đang phát hiện") } icon: { Image(systemName: "circle.fill").foregroundStyle(Color.alert) }
            if walked { Label { Text("Đường đi trong 10 phút") } icon: { Image(systemName: "diamond.fill").foregroundStyle(Color.alert) } }
            if !lost.isEmpty { Label { Text("Mất kết nối") } icon: { Image(systemName: "circle.fill").foregroundStyle(Color(.systemGray)) } }
            if !covered.isEmpty { Label("Riêng tư", systemImage: "eye.slash") }
            if cameras.contains(where: { $0.private == nil && $0.offline != true && $0.events == "failed" }) { Label("Không báo sự kiện", systemImage: "bell.slash") }
        }
    }

    private func heading(_ title: String, tip: String, opens tab: String) -> some View {
        HStack(spacing: 0) {
            Text(title).font(.headline).accessibilityAddTraits(.isHeader)
            Tip(tip)
            Spacer()
            if session.layout.shownTabs.contains(tab) {
                Button("Xem tất cả") { openTab(tab) }.frame(minHeight: 44).accessibilityLabel("Xem tất cả \(title.lowercased())")
            }
        }
        .padding(.horizontal)
    }

    /// Whether the map draws somebody's way from one camera to another.
    private var walked: Bool {
        HouseMap.trail(events: events, stops: Dictionary((map?.pins ?? []).map { ($0.cameraId, $0.center) }) { a, _ in a }, now: now, within: HouseScene.trailFor).count > 1
    }

    /// The cameras that need a button on the map: the pins can be tapped, and the pictures are listed below.
    private var named: [Camera] {
        let pinned = Set((map?.pins ?? []).map(\.cameraId))
        return session.layout.sorted(cameras).filter { camera in
            turning || speaking || !session.layout.shownHome.contains("cameras") || !pinned.contains(camera.id) || active.count > 1 && active.contains { $0.cameraId == camera.id } // one alone is already in the headline
        }
    }

    private var quiet: [Camera] { cameras.filter { $0.private == nil && $0.offline != true && $0.events?.isEmpty == false } }
    private var lost: Set<String> { Set(cameras.filter { $0.private == nil && $0.offline == true }.map(\.id)) }
    private var covered: Set<String> { Set(cameras.filter { $0.private != nil }.map(\.id)) }

    private var active: [CameraEvent] {
        events.filter { now.timeIntervalSince($0.date) < HouseScene.activeFor && !lost.contains($0.cameraId) && !covered.contains($0.cameraId) }
    }

    /// The one sentence a person opens the app for.
    private var status: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(headline).font(.title2.bold()).contentTransition(.opacity)
            Label(offline ? "Mất kết nối tới máy chủ. Đang thử lại." : "Cập nhật lúc \(now.formatted(date: .omitted, time: .shortened))",
                  systemImage: offline ? "wifi.slash" : "dot.radiowaves.left.and.right")
                .font(.subheadline)
                .foregroundStyle(offline ? AnyShapeStyle(.primary) : AnyShapeStyle(Color.muted))
            if !quiet.isEmpty {
                Label("Không nhận được sự kiện từ \(quiet.map(\.name).joined(separator: ", "))", systemImage: "bell.slash").font(.subheadline)
            }
            if !lost.isEmpty {
                Label("Không có hình từ \(cameras.filter { lost.contains($0.id) }.map(\.name).joined(separator: ", "))", systemImage: "video.slash").font(.subheadline)
            }
            if !covered.isEmpty {
                Label("Đang che riêng tư: \(cameras.filter { covered.contains($0.id) }.map(\.name).joined(separator: ", "))", systemImage: "eye.slash").font(.subheadline)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal)
        .accessibilityElement(children: .combine)
        .animation(reduceMotion ? nil : .default, value: headline)
    }

    private var headline: String {
        if map == nil { return offline ? tr("Chưa xem được nhà") : tr("Đang xem nhà") }
        if offline { return tr("Chưa rõ tình hình") } // silence must not read as calm
        if cameras.isEmpty { return tr("Chưa có camera") }
        let open = alerts.filter(\.takenBy.isEmpty)
        if let latest = active.first { return open.isEmpty ? tr("\(latest.label) ở \(latest.cameraName)") : tr("\(latest.label) ở \(latest.cameraName), \(open.count) việc cần xem") }
        if !open.isEmpty { return open.count == 1 ? tr("Có việc cần xem") : tr("\(open.count) việc cần xem") }
        let dead = cameras.filter { lost.contains($0.id) } // no picture must not read as calm either
        if dead.isEmpty {
            if !alerts.isEmpty { return tr("Đang có người lo việc nhà") }
            let silent = quiet.filter { $0.events == "failed" || quiet.count == cameras.count }
            if silent.isEmpty { return tr("Không có cảnh báo") }
            return silent.count == 1 ? tr("\(silent[0].name) không báo sự kiện") : tr("\(silent.count) camera không báo sự kiện")
        }
        return dead.count == 1 ? tr("\(dead[0].name) mất kết nối") : tr("\(dead.count) camera mất kết nối")
    }

    private var answers: some View {
        ScrollView(.horizontal) {
            HStack(alignment: .top, spacing: 12) {
                if session.role != .viewer {
                    Button { asking = true } label: {
                        VStack(alignment: .leading, spacing: 6) {
                            Image(systemName: "bubble.left.and.text.bubble.right.fill").font(.title3)
                            Text("Trợ lý nhà").font(.headline)
                        }
                        .frame(minHeight: 72, maxHeight: .infinity, alignment: .topLeading)
                        .padding(16)
                        .foregroundStyle(Color.onAccent)
                        .background(.tint, in: .rect(cornerRadius: 18))
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("Hỏi điều đang diễn ra trong nhà")
                }
                ForEach(questions.questions) { AnswerCard(question: $0, now: now) }
            }
            .fixedSize(horizontal: false, vertical: true) // every card as high as the highest
            .padding(.horizontal)
        }
        .scrollIndicators(.hidden)
    }

    private func house(_ map: HouseMap) -> some View {
        HouseScene(map: map.only(editing ? 0 : floor), cameras: cameras, events: editing ? [] : events, selected: editing ? picked : nil, now: now, lost: lost.union(covered), turns: alone) { id in
            if editing { picked = id } else { opened = cameras.first { $0.id == id } }
        }
            .accessibilityLabel("Mô hình 3D của nhà với \(map.pins.count) camera")
            .overlay(alignment: .topLeading) { if !editing, let scans = map.scans, scans.count > 1 { FloorPicker(scans: scans, floor: $floor).padding(12) } }
            .overlay(alignment: .topTrailing) {
                if !editing {
                    HStack(spacing: 8) {
                        Tip("map").background(Color.page, in: .circle)
                        Button { withAnimation(reduceMotion ? nil : .default) { turning.toggle() } } label: {
                            Image(systemName: turning ? "arrow.down.right.and.arrow.up.left" : "arrow.up.left.and.arrow.down.right").font(.body.weight(.semibold)).frame(width: 44, height: 44).background(Color.page, in: .circle)
                        }
                        .buttonStyle(.plain).accessibilityLabel(turning ? "Thu nhỏ bản đồ" : "Mở bản đồ lớn để xoay")
                    }
                    .padding(12)
                }
            }
            .overlay(alignment: .bottom) {
                // The same cameras as buttons, for VoiceOver and for markers that hide behind walls.
                ScrollView(.horizontal) {
                    HStack {
                        ForEach(editing ? [] : named) { camera in
                            let active = self.active.first { $0.cameraId == camera.id }
                            Button { opened = camera } label: {
                                Label(active.map { "\(camera.name): \($0.label.lowercased())" } ?? camera.name, systemImage: active?.symbol ?? camera.trouble?.symbol ?? "web.camera")
                                    .font(.subheadline.weight(.medium))
                                    .padding(.horizontal, 14)
                                    .frame(minHeight: 44)
                                    .foregroundStyle(active == nil ? AnyShapeStyle(.primary) : AnyShapeStyle(.black))
                                    .background(active == nil ? AnyShapeStyle(Color.page) : AnyShapeStyle(Color.alert), in: .capsule)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal)
                }
                .scrollIndicators(.hidden)
                .padding(.bottom, 12)
            }
    }

    /// Only the map is on the screen.
    private var alone: Bool { turning || editing }

    private func edit() { (draft, picked, turning, editing) = (map ?? HouseMap(), nil, false, true) }

    private var emptyMap: some View {
        VStack(alignment: .leading, spacing: 12) {
            Label("Chưa có bản đồ nhà", systemImage: "cube.transparent").font(.headline)
            Text(session.role == .admin ? "Quét nhà bằng iPhone có LiDAR hoặc nhập kích thước phòng, rồi đặt camera vào mô hình."
                : "Quản trị viên chưa dựng bản đồ. Bạn vẫn xem được camera ở mục Camera.").foregroundStyle(Color.muted)
            if session.role == .admin { Button("Dựng bản đồ", action: edit).prominent() }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(16)
        .background(Color.card, in: .rect(cornerRadius: 18))
        .padding(.horizontal)
    }

    private func take(_ alert: HouseAlert, _ mine: Bool) async {
        do { try await api.perform(mine ? "POST" : "DELETE", "/api/alerts/\(alert.id)/take") } catch where !error.isCancellation { self.error = error } catch {}
        await loadEvents()
    }

    private func load() async {
        do {
            map = try await api.get("/api/map")
            cameras = try await api.get("/api/cameras")
            refreshed = Date()
        } catch {} // loadEvents tries again and shows the lost connection
        await loadEvents()
    }

    private func loadEvents() async {
        do {
            if map == nil { map = try await api.get("/api/map") }
            cameras = try await api.get("/api/cameras")
            let all: [HouseAlert] = try await api.get("/api/alerts")
            alerts = all.filter { $0.endedAt == 0 && $0.takenBy.isEmpty } + all.filter { $0.endedAt == 0 && !$0.takenBy.isEmpty } // what nobody has taken yet comes first
            events = try await api.get("/api/events")
            questions = (try? await api.get("/api/questions")) ?? questions // old answers show their own age
            kids = (try? await api.get("/api/children")) ?? kids // an older server has none
            now = Date()
            offline = false
        } catch where !error.isCancellation {
            offline = true // shown in the headline; the next try is seconds away
        } catch {}
    }
}

/// Shows the whole home or one scan of it, such as a floor.
private struct FloorPicker: View {
    var scans: [HouseMap.Scan]
    @Binding var floor: Int

    var body: some View {
        Menu {
            Picker("Phần nhà đang xem", selection: $floor) {
                Text("Cả nhà").tag(0)
                ForEach(scans) { Text($0.name).tag($0.id) }
            }
        } label: { Chip(text: scans.first { $0.id == floor }?.name ?? tr("Cả nhà"), on: floor != 0) }
            .accessibilityLabel("Phần nhà đang xem")
    }
}

struct AnswerCard: View {
    var question: Question
    var now: Date

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(question.text).font(.subheadline).foregroundStyle(Color.muted).lineLimit(2)
            Label {
                Text(question.answer.isEmpty ? tr("Chưa hỏi lần nào") : question.answer).font(.headline).lineLimit(3)
            } icon: {
                Image(systemName: symbol).foregroundStyle(tint)
            }
            if question.answeredAt > 0 {
                Text(Date(timeIntervalSince1970: TimeInterval(question.answeredAt)), format: .relative(presentation: .named))
                    .font(.subheadline).foregroundStyle(Color.muted)
            }
        }
        .frame(width: 230, alignment: .topLeading)
        .frame(minHeight: 72, maxHeight: .infinity, alignment: .topLeading)
        .padding(16)
        .background(Color.card, in: .rect(cornerRadius: 18))
        .accessibilityElement(children: .combine)
    }

    private var symbol: String {
        switch question.state {
        case "yes": "checkmark.diamond.fill"
        case "no": "xmark.diamond.fill"
        case "error": "exclamationmark.triangle.fill"
        default: "questionmark.diamond.fill"
        }
    }

    private var tint: AnyShapeStyle {
        switch question.state {
        case "yes": AnyShapeStyle(.tint)
        case "error": AnyShapeStyle(Color.alert)
        default: AnyShapeStyle(Color.muted)
        }
    }
}

struct AskView: View {
    let api: API
    var cameras: [Camera]
    @State var saved: [Question]
    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @State private var text = ""
    @State private var cameraId = ""
    @State private var minutes = 30
    @State private var answer: Answer?
    @State private var busy = false
    @State private var unpinning: Question?
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    TextField("Cổng đã đóng chưa?", text: $text, axis: .vertical).lineLimit(1 ... 4)
                    if text.isEmpty {
                        ForEach([tr("Có xe lạ trước nhà không?"), tr("Có ai trong sân không?"), tr("Đèn phòng khách còn bật không?")], id: \.self) { example in
                            Button(example, systemImage: "text.bubble") { text = example }
                        }
                    }
                    Picker("Nhìn từ", selection: $cameraId) {
                        Text("Mọi camera").tag("")
                        ForEach(cameras) { Text($0.name).tag($0.id) }
                    }
                    Button {
                        run { answer = try await api.send("POST", "/api/ask", ["text": text, "cameraId": cameraId]) }
                    } label: { Text("Hỏi ngay").frame(maxWidth: .infinity, minHeight: 30) }
                    .prominent()
                    .disabled(text.isEmpty || busy)
                    if busy { ProgressView("Đang xem hình từ camera") }
                    if let answer { Text(answer.answer).font(.headline) }
                } footer: {
                    Text("Ảnh chụp từ camera được gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động.")
                }
                if session.role == .admin {
                    Section("Hỏi định kỳ") {
                        Picker("Cập nhật", selection: $minutes) {
                            Text("Chỉ khi bấm").tag(0)
                            ForEach([5, 15, 30, 60], id: \.self) { Text("Mỗi \($0) phút").tag($0) }
                        }
                        Button("Ghim lên màn hình nhà") {
                            run {
                                try await api.perform("POST", "/api/questions", Question(text: text, cameraId: cameraId, everyMinutes: minutes))
                                try await reload()
                            }
                        }
                        .disabled(text.isEmpty || busy)
                    }
                }
                if !saved.isEmpty {
                    Section("Đã ghim") {
                        ForEach(saved) { question in
                            HStack {
                                VStack(alignment: .leading) {
                                    Text(question.text)
                                    if !question.answer.isEmpty { Text(question.answer).font(.subheadline).foregroundStyle(Color.muted) }
                                }
                                Spacer()
                                Menu {
                                    if session.role != .viewer {
                                        Button("Hỏi lại", systemImage: "arrow.clockwise") {
                                            run { try await api.perform("POST", "/api/questions/\(question.id)/refresh"); try await reload() }
                                        }
                                    }
                                    if session.role == .admin {
                                        Button("Bỏ ghim", systemImage: "pin.slash", role: .destructive) { unpinning = question }
                                    }
                                } label: {
                                    Label("Tuỳ chọn cho \(question.text)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                                }
                            }
                        }
                    }
                }
            }
            .navigationTitle("Trợ lý nhà").tip("assistant")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { Button("Xong") { dismiss() } }
            .confirmationDialog("Bỏ ghim \(unpinning?.text ?? "")?", isPresented: Binding(get: { unpinning != nil }, set: { if !$0 { unpinning = nil } }),
                                titleVisibility: .visible, presenting: unpinning) { question in
                Button("Bỏ ghim", role: .destructive) { run { try await api.perform("DELETE", "/api/questions/\(question.id)"); try await reload() } }
            } message: { _ in Text("Cả nhà không còn thấy câu trả lời này.") }
            .errorAlert($error)
        }
    }

    private func reload() async throws {
        let fresh: Questions = try await api.get("/api/questions")
        saved = fresh.questions
    }

    private func run(_ work: @escaping () async throws -> Void) {
        busy = true
        Task {
            defer { busy = false }
            do { try await work() } catch where !error.isCancellation { self.error = error } catch {}
        }
    }
}
