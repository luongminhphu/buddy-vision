import SwiftUI

struct EventsView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var events: [CameraEvent]?
    @State private var cameras: [Camera] = []
    @State private var reachedEnd = false
    @State private var camera = ""
    @State private var kind = ""
    @State private var subject = 0
    @State private var known: [Subject] = []
    @State private var date: Date?
    @State private var picking = false
    @State private var opened: CameraEvent?
    @State private var live: Camera?
    @State private var failed: String?
    @State private var older = false
    @State private var error: Error?
    @State private var replay: Replaying?
    @State private var past: [HouseAlert] = []

    private var filtered: Bool { !camera.isEmpty || !kind.isEmpty || subject != 0 || date != nil }

    private var days: [(Date, [CameraEvent])] {
        Dictionary(grouping: events ?? []) { Calendar.current.startOfDay(for: $0.date) }.sorted { $0.key > $1.key }
    }

    var body: some View {
        NavigationStack {
            SoftList {
                if events?.isEmpty == false, let failed { Label(failed, systemImage: "wifi.slash") }
                if !filtered, !past.isEmpty {
                    NavigationLink { PastAlertsView(alerts: past) } label: {
                        Label { Text("Cảnh báo gần đây"); Text(past[0].text) } icon: { Image(systemName: "bell") }
                    }
                }
                if !filtered { NavigationLink { KnownView(api: api) } label: { Label("Người và vật quen", systemImage: "person.text.rectangle") } }
                ForEach(days, id: \.0) { day, list in
                    Section(dayName(day)) {
                        ForEach(list.grouped, id: \.[0].id) { group in 
                            EventRow(api: api, group: group) { opened = $0 }
                                .swipeActions {
                                    if let camera = cameras.first(where: { $0.id == group[0].cameraId }) {
                                        Button("Xem đoạn này", systemImage: "play.fill") { replay = Replaying(camera: camera, from: group[0].at - 10) }.tint(session.accent)
                                    }
                                }
                        }
                    }
                }
                if events?.isEmpty == false, !reachedEnd {
                    Button { Task { await more() } } label: {
                        if older { ProgressView().frame(maxWidth: .infinity) } else { Text("Xem sự kiện cũ hơn") }
                    }
                    .disabled(older)
                }
            }
            .overlay { if events?.isEmpty != false { emptyState } }
            .safeAreaInset(edge: .top) { filters }
            .navigationTitle("Sự kiện").tip("seen")
            .navigationBarTitleDisplayMode(.inline)
            .replays($replay, api: api) { live = $0 }
            .errorAlert($error)
            .navigationDestination(item: $live) { CameraView(api: api, camera: $0) }
            .sheet(item: $opened) { event in
                EventDetail(api: api, events: events ?? [], event: event, changed: { event in
                    if let i = events?.firstIndex(where: { $0.id == event.id }) { events?[i] = event }
                }) { id in live = cameras.first { $0.id == id } }
            }
            .sheet(isPresented: $picking) {
                NavigationStack {
                    DatePicker("Ngày", selection: Binding(get: { date ?? Date() }, set: { date = $0; picking = false }), in: ...Date(), displayedComponents: .date)
                        .datePickerStyle(.graphical).padding()
                        .navigationTitle("Từ ngày này về trước").navigationBarTitleDisplayMode(.inline)
                        .toolbar { Button("Đóng") { picking = false } }
                }
                .presentationDetents([.medium, .large])
            }
            .refreshable { await load() }
            .onChange(of: asked) { events = nil } // the old list does not fit the new filter
            .task(id: asked) { await load() }
        }
    }

    private var asked: String { "\(camera)#\(kind)#\(subject)#\(date?.timeIntervalSince1970 ?? 0)" }

    private var filters: some View {
        ScrollView(.horizontal) {
            HStack {
                if filtered { Button("Bỏ lọc", action: clear).frame(minHeight: 44) } // first, so that it is never past the edge
                Menu {
                    Picker("Camera", selection: $camera) {
                        Text("Mọi camera").tag("")
                        ForEach(cameras) { Text($0.name).tag($0.id) }
                    }
                } label: { Chip(text: cameras.first { $0.id == camera }?.name ?? tr("Camera"), on: !camera.isEmpty) }
                Menu {
                    Picker("Loại", selection: $kind) {
                        Text("Mọi loại").tag("")
                        ForEach(CameraEvent.kinds, id: \.self) { Label(CameraEvent.label($0), systemImage: CameraEvent.symbol($0)).tag($0) }
                    }
                } label: { Chip(text: kind.isEmpty ? tr("Loại") : CameraEvent.label(kind), on: !kind.isEmpty) }
                if !known.isEmpty {
                    Menu {
                        Picker("Tên", selection: $subject) {
                            Text("Mọi tên").tag(0)
                            ForEach(known) { Label($0.name, systemImage: Subject.symbol($0.kind)).tag($0.id) }
                        }
                    } label: { Chip(text: known.first { $0.id == subject }?.name ?? tr("Tên"), on: subject != 0) }
                }
                Button { picking = true } label: { Chip(text: date.map { tr("Đến \($0.formatted(.dateTime.day().month()))") } ?? tr("Ngày"), on: date != nil) }
            }
            .padding(.horizontal)
        }
        .scrollIndicators(.hidden)
        .padding(.vertical, 6)
        .background(.bar)
    }

    @ViewBuilder
    private var emptyState: some View {
        if let failed {
            ContentUnavailableView {
                Label("Chưa tải được sự kiện", systemImage: "wifi.slash")
            } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
        } else if events == nil {
            ProgressView()
        } else if filtered {
            ContentUnavailableView {
                Label("Không có sự kiện khớp bộ lọc", systemImage: "line.3.horizontal.decrease.circle")
            } actions: { Button("Bỏ lọc", action: clear) }
        } else {
            ContentUnavailableView {
                Label("Chưa có sự kiện", systemImage: "clock")
            } description: { Text("Khi camera phát hiện người, xe hay chuyển động, bạn sẽ thấy ở đây.") } actions: { HelpLink("no-events") }
        }
    }

    private func clear() { (camera, kind, subject, date) = ("", "", 0, nil) }

    private func path(before: Int? = nil) -> String {
        var items: [URLQueryItem] = []
        if !camera.isEmpty { items.append(.init(name: "camera", value: camera)) }
        if !kind.isEmpty { items.append(.init(name: "kind", value: kind)) }
        if subject != 0 { items.append(.init(name: "subject", value: String(subject))) }
        if let date, let next = Calendar.current.date(byAdding: .day, value: 1, to: Calendar.current.startOfDay(for: date)) {
            items.append(.init(name: "until", value: String(Int(next.timeIntervalSince1970))))
        }
        if let before { items.append(.init(name: "before", value: String(before))) }
        var parts = URLComponents()
        parts.path = "/api/events"
        parts.queryItems = items.isEmpty ? nil : items
        return parts.string ?? "/api/events"
    }

    private func load() async {
        do {
            cameras = try await api.get("/api/cameras")
            known = (try? await api.get("/api/subjects")) ?? known
            let alerts: [HouseAlert]? = try? await api.get("/api/alerts")
            past = alerts.map { Array($0.filter { $0.endedAt > 0 }.prefix(20)) } ?? past
            let list: [CameraEvent] = try await api.get(path())
            (events, reachedEnd, failed) = (list, list.count < 50, nil)
        } catch where !error.isCancellation {
            failed = error.localizedDescription // an older list is still worth reading
        } catch {}
    }

    private func more() async {
        guard let last = events?.last else { return }
        older = true
        defer { older = false }
        do {
            let list: [CameraEvent] = try await api.get(path(before: last.id))
            guard events?.last?.id == last.id else { return }
            reachedEnd = list.count < 50
            events? += list
        } catch where !error.isCancellation { self.error = error } catch {}
    }
}

func dayName(_ day: Date) -> String {
    let date = day.formatted(.dateTime.weekday(.wide).day().month())
    return Calendar.current.isDateInToday(day) ? tr("Hôm nay, \(date)") : Calendar.current.isDateInYesterday(day) ? tr("Hôm qua, \(date)") : date
}

/// What the house was warned about, and who took care of it.
private struct PastAlertsView: View {
    var alerts: [HouseAlert]

    var body: some View {
        SoftList {
            ForEach(alerts) { alert in
                Label {
                    Text(alert.text)
                    Text(alert.date.formatted(.relative(presentation: .named)) + (alert.takenBy.isEmpty ? "" : tr(", \(alert.takenBy) đã lo"))).foregroundStyle(Color.muted)
                } icon: { Image(systemName: Watch.symbol(alert.kind)) }
            }
        }
        .navigationTitle("Cảnh báo gần đây").navigationBarTitleDisplayMode(.inline)
    }
}

/// A filter that opens a menu, filled in while it is on.
struct Chip: View {
    var text: String
    var on: Bool

    var body: some View {
        HStack(spacing: 6) { Text(text); Image(systemName: "chevron.down").font(.caption.weight(.bold)) }
            .font(.subheadline.weight(.medium))
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .foregroundStyle(on ? AnyShapeStyle(Color.onAccent) : AnyShapeStyle(.primary))
            .background(on ? AnyShapeStyle(.tint) : AnyShapeStyle(Color(.secondarySystemFill)), in: .capsule)
    }
}
