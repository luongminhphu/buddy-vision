import SwiftUI

struct EventsView: View {
    let api: API
    @State private var events: [CameraEvent]?
    @State private var cameras: [Camera] = []
    @State private var reachedEnd = false
    @State private var camera = ""
    @State private var kind = ""
    @State private var date: Date?
    @State private var picking = false
    @State private var opened: CameraEvent?
    @State private var live: Camera?
    @State private var failed: String?

    private var filtered: Bool { !camera.isEmpty || !kind.isEmpty || date != nil }

    private var days: [(Date, [CameraEvent])] {
        Dictionary(grouping: events ?? []) { Calendar.current.startOfDay(for: $0.date) }.sorted { $0.key > $1.key }
    }

    var body: some View {
        NavigationStack {
            SoftList {
                ForEach(days, id: \.0) { day, list in
                    Section(day.formatted(.dateTime.weekday(.wide).day().month())) {
                        ForEach(list.grouped, id: \.[0].id) { group in EventRow(api: api, group: group) { opened = $0 } }
                    }
                }
                if events?.isEmpty == false, !reachedEnd {
                    Button("Xem sự kiện cũ hơn") { Task { await more() } }
                }
            }
            .overlay { if events?.isEmpty != false { emptyState } }
            .safeAreaInset(edge: .top) { filters }
            .navigationTitle("Sự kiện")
            .navigationBarTitleDisplayMode(.inline)
            .navigationDestination(item: $live) { CameraView(api: api, camera: $0) }
            .sheet(item: $opened) { event in
                EventDetail(api: api, events: events ?? [], event: event) { id in live = cameras.first { $0.id == id } }
            }
            .sheet(isPresented: $picking) {
                NavigationStack {
                    DatePicker("Ngày", selection: Binding(get: { date ?? Date() }, set: { date = $0; picking = false }), in: ...Date(), displayedComponents: .date)
                        .datePickerStyle(.graphical).padding()
                        .navigationTitle("Xem từ ngày").navigationBarTitleDisplayMode(.inline)
                        .toolbar { Button("Đóng") { picking = false } }
                }
                .presentationDetents([.medium, .large])
            }
            .refreshable { await load() }
            .task(id: "\(camera)#\(kind)#\(date?.timeIntervalSince1970 ?? 0)") { await load() }
        }
    }

    private var filters: some View {
        ScrollView(.horizontal) {
            HStack {
                Menu {
                    Picker("Camera", selection: $camera) {
                        Text("Mọi camera").tag("")
                        ForEach(cameras) { Text($0.name).tag($0.id) }
                    }
                } label: { chip(cameras.first { $0.id == camera }?.name ?? "Mọi camera", on: !camera.isEmpty) }
                Menu {
                    Picker("Loại", selection: $kind) {
                        Text("Mọi loại").tag("")
                        ForEach(CameraEvent.kinds, id: \.self) { Label(CameraEvent.label($0), systemImage: CameraEvent.symbol($0)).tag($0) }
                    }
                } label: { chip(kind.isEmpty ? "Mọi loại" : CameraEvent.label(kind), on: !kind.isEmpty) }
                Button { picking = true } label: { chip(date.map { "Đến \($0.formatted(.dateTime.day().month()))" } ?? "Mọi ngày", on: date != nil) }
                if filtered { Button("Bỏ lọc", action: clear).frame(minHeight: 44) }
            }
            .padding(.horizontal)
        }
        .scrollIndicators(.hidden)
        .padding(.vertical, 6)
        .background(.bar)
    }

    private func chip(_ text: String, on: Bool) -> some View {
        HStack(spacing: 6) { Text(text); Image(systemName: "chevron.down").font(.caption.weight(.bold)) }
            .font(.subheadline.weight(.medium))
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .foregroundStyle(on ? AnyShapeStyle(Color.onAccent) : AnyShapeStyle(.primary))
            .background(on ? AnyShapeStyle(.tint) : AnyShapeStyle(Color(.secondarySystemFill)), in: .capsule)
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
            ContentUnavailableView("Chưa có sự kiện", systemImage: "clock",
                                   description: Text("Khi camera phát hiện người, xe hay chuyển động, bạn sẽ thấy ở đây."))
        }
    }

    private func clear() { (camera, kind, date) = ("", "", nil) }

    private func path(before: Int? = nil) -> String {
        var items: [URLQueryItem] = []
        if !camera.isEmpty { items.append(.init(name: "camera", value: camera)) }
        if !kind.isEmpty { items.append(.init(name: "kind", value: kind)) }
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
            let list: [CameraEvent] = try await api.get(path())
            (events, reachedEnd, failed) = (list, list.count < 50, nil)
        } catch where !error.isCancellation {
            (events, failed) = (nil, error.localizedDescription)
        } catch {}
    }

    private func more() async {
        guard let last = events?.last, let older: [CameraEvent] = try? await api.get(path(before: last.id)) else { return }
        guard events?.last?.id == last.id else { return }
        reachedEnd = older.count < 50
        events? += older
    }
}
