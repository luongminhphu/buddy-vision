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
    @State private var alerts: [HouseAlert] = []
    @State private var now = Date()
    @State private var refreshed = Date()
    @State private var offline = false
    @State private var opened: Camera?
    @State private var beside: Camera? // where a walk began
    @State private var editing = false
    @State private var asking = false
    @State private var turning = false
    @State private var moment: CameraEvent?
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 24) {
                    status
                    ForEach(alerts) { alert in
                        AlertCard(alert: alert, open: {
                            beside = cameras.first { $0.id == alert.fromCameraId }
                            opened = cameras.first { $0.id == alert.cameraId }
                        }, take: { await take(alert, $0) }).padding(.horizontal)
                    }
                    ForEach(session.layout.shownHome, id: \.self) { section($0) }
                    Button("Cá nhân hoá", systemImage: "arrow.up.arrow.down") { arranging = true }
                        .buttonStyle(.bordered)
                }
                .padding(.bottom, 24)
            }
            .background(Color.page)
            .navigationTitle("Nhà")
            .toolbarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { LogoView(own: session.layout.logo, size: 34) }.sharedBackgroundVisibility(.hidden)
                if session.role == .admin, map != nil {
                    ToolbarItem { Button("Sửa bản đồ", systemImage: "pencil.and.ruler") { editing = true } }
                }
            }
            .sheet(isPresented: $arranging) { NavigationStack { ArrangeView(api: api).toolbar { Button("Xong") { arranging = false } } } }
            .navigationDestination(item: $opened) { CameraView(api: api, camera: $0, second: beside) }
            .onChange(of: opened) { if opened == nil { beside = nil } }
            .sheet(isPresented: $asking, onDismiss: { Task { await load() } }) { AskView(api: api, cameras: cameras, saved: questions.questions) }
            .fullScreenCover(isPresented: $editing) {
                MapEditor(api: api, map: map ?? HouseMap(), cameras: cameras) { map = $0 }
            }
            .sheet(item: $moment) { event in EventDetail(api: api, events: events, event: event, watch: { id in opened = cameras.first { $0.id == id } }) }
            .fullScreenCover(isPresented: $turning) {
                NavigationStack {
                    VStack(spacing: 0) {
                        BigMapTest(map: map ?? HouseMap(), cameras: cameras, events: events, now: now, lost: lost)
                        Text("Kéo để xoay, chụm để phóng. Chạm vào camera để xem.").font(.subheadline).foregroundStyle(Color.muted).multilineTextAlignment(.center).padding()
                    }
                    .background(UserDefaults.standard.integer(forKey: "maptest") == 6 ? Color.clear : Color.card)
                    .navigationTitle("Bản đồ nhà").navigationBarTitleDisplayMode(.inline)
                    .toolbar { Button("Xong") { turning = false } }
                }
            }
            .task {
                await load()
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(5))
                    await loadEvents()
                }
            }
            .errorAlert($error)
        }
    }

    @ViewBuilder
    private func section(_ name: String) -> some View {
        switch name {
        case "map":
            Group {
                if let map {
                    if map.surfaces.isEmpty { emptyMap } else { house(map) }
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
            .containerRelativeFrame(.vertical) { height, _ in max(320, height * 0.44) }
            .background { SoftDiamonds() }
            .background(Color.card)
            .clipShape(.rect(cornerRadius: 24))
            .padding(.horizontal)
        case "assistant":
            if questions.enabled { answers }
        case "cameras":
            if !cameras.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    heading("Camera", opens: "cameras")
                    ScrollView(.horizontal) {
                        HStack(spacing: 12) {
                            ForEach(session.layout.sorted(cameras)) { camera in
                                Button { opened = camera } label: {
                                    VStack(alignment: .leading, spacing: 6) {
                                        Snapshot(api: api, camera: camera, refreshed: refreshed).frame(width: 220)
                                        CameraCaption(camera: camera, event: active.first { $0.cameraId == camera.id })
                                    }
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal)
                    }
                    .scrollIndicators(.hidden)
                }
            }
        default:
            VStack(alignment: .leading, spacing: 10) {
                heading("Vừa xảy ra", opens: "events")
                VStack(spacing: 0) {
                    ForEach(events.grouped.prefix(4), id: \.[0].id) { group in
                        EventRow(api: api, group: group) { moment = $0 }.padding(.vertical, 8)
                    }
                    if events.isEmpty { Text("Chưa có sự kiện nào.").foregroundStyle(Color.muted).frame(minHeight: 48) }
                }
                .padding(.horizontal, 14)
                .background(Color.card, in: .rect(cornerRadius: 18))
                .padding(.horizontal)
            }
        }
    }

    private func heading(_ title: String, opens tab: String) -> some View {
        HStack {
            Text(title).font(.title3.bold()).accessibilityAddTraits(.isHeader)
            Spacer()
            if session.layout.shownTabs.contains(tab) {
                Button("Xem tất cả") { openTab(tab) }.frame(minHeight: 44).accessibilityLabel("Xem tất cả \(title.lowercased())")
            }
        }
        .padding(.horizontal)
    }

    private var quiet: [Camera] { cameras.filter { $0.offline != true && $0.events?.isEmpty == false } }
    private var lost: Set<String> { Set(cameras.filter { $0.offline == true }.map(\.id)) }

    private var active: [CameraEvent] {
        events.filter { now.timeIntervalSince($0.date) < HouseScene.activeFor && !lost.contains($0.cameraId) }
    }

    /// The one sentence a person opens the app for.
    private var status: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(headline).font(.title.bold()).contentTransition(.opacity)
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
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal)
        .accessibilityElement(children: .combine)
        .animation(.default, value: headline)
    }

    private var headline: String {
        if map == nil { return offline ? "Chưa xem được nhà" : "Đang xem nhà" }
        if offline { return "Chưa rõ tình hình" } // silence must not read as calm
        if cameras.isEmpty { return "Chưa có camera" }
        if alerts.contains(where: { $0.takenBy.isEmpty }) { return "Có việc cần xem" }
        if let latest = active.first { return "\(latest.label) ở \(latest.cameraName)" }
        let dead = cameras.filter { $0.offline == true } // no picture must not read as calm either
        if dead.isEmpty {
            if !alerts.isEmpty { return "Đang có người lo việc nhà" }
            let silent = quiet.filter { $0.events == "failed" || quiet.count == cameras.count }
            if silent.isEmpty { return "Nhà đang yên tĩnh" }
            return silent.count == 1 ? "\(silent[0].name) không báo sự kiện" : "\(silent.count) camera không báo sự kiện"
        }
        return dead.count == 1 ? "\(dead[0].name) mất kết nối" : "\(dead.count) camera mất kết nối"
    }

    private var answers: some View {
        ScrollView(.horizontal) {
            HStack(alignment: .top, spacing: 12) {
                if session.role != .viewer {
                    Button { asking = true } label: {
                        VStack(alignment: .leading, spacing: 6) {
                            Image(systemName: "bubble.left.and.text.bubble.right.fill").font(.title3)
                            Text("Trợ lý Nhà").font(.headline)
                        }
                        .frame(minHeight: 72, alignment: .topLeading)
                        .padding(14)
                        .foregroundStyle(Color.onAccent)
                        .background(.tint, in: .rect(cornerRadius: 18))
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("Hỏi điều đang diễn ra trong nhà")
                }
                ForEach(questions.questions) { AnswerCard(question: $0, now: now) }
            }
            .padding(.horizontal)
        }
        .scrollIndicators(.hidden)
    }

    private func house(_ map: HouseMap) -> some View {
        Group {
            // Only one 3D view at a time: a second one stops drawing, or never starts.
            if turning || editing { Color.clear } else {
                HouseScene(map: map, cameras: cameras, events: events, selected: nil, now: now, lost: lost) { id in opened = cameras.first { $0.id == id } }
            }
        }
            .accessibilityLabel("Mô hình 3D của nhà với \(map.pins.count) camera")
            .overlay(alignment: .topTrailing) {
                Button { turning = true } label: {
                    Image(systemName: "arrow.up.left.and.arrow.down.right").font(.body.weight(.semibold)).frame(width: 44, height: 44).background(Color.page, in: .circle)
                }
                .buttonStyle(.plain).padding(12).accessibilityLabel("Mở bản đồ lớn để xoay")
            }
            .overlay(alignment: .bottom) {
                // The same cameras as buttons, for VoiceOver and for markers that hide behind walls.
                ScrollView(.horizontal) {
                    HStack {
                        ForEach(session.layout.sorted(cameras)) { camera in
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

    private var emptyMap: some View {
        ContentUnavailableView {
            Label("Chưa có bản đồ nhà", systemImage: "cube.transparent")
        } description: {
            Text(session.role == .admin ? "Quét nhà bằng iPhone có LiDAR hoặc nhập kích thước phòng, rồi đặt camera vào mô hình."
                : "Quản trị viên chưa dựng bản đồ. Bạn vẫn xem được camera ở mục Camera.")
        } actions: {
            if session.role == .admin { Button("Dựng bản đồ") { editing = true }.prominent() }
        }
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
            events = try await api.get("/api/events")
            questions = try await api.get("/api/questions")
            let all: [HouseAlert] = try await api.get("/api/alerts")
            alerts = all.filter { $0.endedAt == 0 }
            now = Date()
            offline = false
        } catch where !error.isCancellation {
            offline = true // shown in the headline; the next try is seconds away
        } catch {}
    }
}

struct AnswerCard: View {
    var question: Question
    var now: Date

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(question.text).font(.subheadline).foregroundStyle(Color.muted).lineLimit(2)
            Label {
                Text(question.answer.isEmpty ? "Chưa hỏi lần nào" : question.answer).font(.headline).lineLimit(3)
            } icon: {
                Image(systemName: symbol).foregroundStyle(tint)
            }
            if question.answeredAt > 0 {
                Text(Date(timeIntervalSince1970: TimeInterval(question.answeredAt)), format: .relative(presentation: .named))
                    .font(.footnote).foregroundStyle(Color.muted)
            }
        }
        .frame(width: 230, alignment: .topLeading)
        .frame(minHeight: 72, alignment: .topLeading)
        .padding(14)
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
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                Section {
                    TextField("Cổng đã đóng chưa?", text: $text, axis: .vertical).lineLimit(1 ... 4)
                    if text.isEmpty {
                        ForEach(["Có xe lạ trước nhà không?", "Có ai trong sân không?", "Đèn phòng khách còn bật không?"], id: \.self) { example in
                            Button(example, systemImage: "text.bubble") { text = example }
                        }
                    }
                    Picker("Nhìn từ", selection: $cameraId) {
                        Text("Mọi camera").tag("")
                        ForEach(cameras) { Text($0.name).tag($0.id) }
                    }
                    Button("Hỏi ngay") {
                        run { answer = try await api.send("POST", "/api/ask", ["text": text, "cameraId": cameraId]) }
                    }
                    .disabled(text.isEmpty || busy)
                    if busy { ProgressView("Đang xem hình từ camera") }
                    if let answer { Text(answer.answer).font(.title3.weight(.semibold)) }
                } footer: {
                    Text("Ảnh chụp từ camera được gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động.")
                }
                if session.role == .admin {
                    Section("Hỏi định kỳ") {
                        Picker("Cập nhật", selection: $minutes) {
                            Text("Chỉ khi bấm").tag(0)
                            ForEach([5, 15, 30, 60], id: \.self) { Text("Mỗi \($0) phút").tag($0) }
                        }
                        Button("Ghim lên màn hình Nhà") {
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
                                        Button("Bỏ ghim", systemImage: "pin.slash", role: .destructive) {
                                            run { try await api.perform("DELETE", "/api/questions/\(question.id)"); try await reload() }
                                        }
                                    }
                                } label: {
                                    Label("Tuỳ chọn cho \(question.text)", systemImage: "ellipsis").labelStyle(.iconOnly).frame(width: 44, height: 44)
                                }
                            }
                        }
                    }
                }
            }
            .navigationTitle("Trợ lý Nhà")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { Button("Xong") { dismiss() } }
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

struct BigMapTest: View {
    var map: HouseMap, cameras: [Camera], events: [CameraEvent], now: Date, lost: Set<String>
    @State private var late = false
    @State private var selected: String?
    let v = UserDefaults.standard.integer(forKey: "maptest")
    var body: some View {
        Group {
            if v != 1 || late {
                HouseScene(map: map, cameras: cameras, events: v == 2 ? [] : events, selected: selected, now: now, lost: lost, turns: v != 4) { _ in }
                    .frame(height: v == 3 ? 440 : nil)
            } else { Color.clear }
        }
        .task { try? await Task.sleep(for: .seconds(1)); late = true }
        .onAppear { if v == 5 { selected = cameras.first?.id } }
    }
}
