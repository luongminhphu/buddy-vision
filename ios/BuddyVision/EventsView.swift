import SwiftUI

struct EventsView: View {
    let api: API
    @State private var events: [CameraEvent]?
    @State private var reachedEnd = false
    @State private var camera = ""
    @State private var kind = ""
    @State private var error: Error?

    private var shown: [CameraEvent] {
        (events ?? []).filter { (camera.isEmpty || $0.cameraId == camera) && (kind.isEmpty || $0.kind == kind) }
    }

    private var days: [(Date, [CameraEvent])] {
        Dictionary(grouping: shown) { Calendar.current.startOfDay(for: $0.date) }.sorted { $0.key > $1.key }
    }

    var body: some View {
        NavigationStack {
            List {
                ForEach(days, id: \.0) { day, list in
                    Section(day.formatted(.dateTime.weekday(.wide).day().month())) {
                        ForEach(list) { event in
                            Label {
                                HStack {
                                    VStack(alignment: .leading) {
                                        Text(event.label)
                                        Text(event.cameraName).font(.subheadline).foregroundStyle(Color.muted)
                                    }
                                    Spacer()
                                    Text(event.date, format: .dateTime.hour().minute()).monospacedDigit().foregroundStyle(Color.muted)
                                }
                            } icon: {
                                Image(systemName: event.symbol).foregroundStyle(event.kind == "tamper" ? AnyShapeStyle(Color.alert) : AnyShapeStyle(.tint))
                            }
                            .accessibilityElement(children: .combine)
                        }
                    }
                }
                if events?.isEmpty == false, !reachedEnd {
                    Button("Xem sự kiện cũ hơn") { Task { await more() } }
                }
            }
            .overlay {
                if events == nil, error == nil { ProgressView() }
                if events?.isEmpty == true {
                    ContentUnavailableView("Chưa có sự kiện", systemImage: "clock",
                                           description: Text("Sự kiện do chính camera phát hiện sẽ hiện ở đây. Hãy bật phát hiện người hoặc chuyển động trên camera."))
                }
            }
            .overlay {
                if events?.isEmpty == false, shown.isEmpty, reachedEnd {
                    ContentUnavailableView {
                        Label("Không có sự kiện khớp bộ lọc", systemImage: "line.3.horizontal.decrease.circle")
                    } actions: {
                        Button("Bỏ lọc") { (camera, kind) = ("", "") }
                    }
                }
            }
            .navigationTitle("Sự kiện")
            .toolbar {
                Menu("Lọc", systemImage: camera.isEmpty && kind.isEmpty ? "line.3.horizontal.decrease" : "line.3.horizontal.decrease.circle.fill") {
                    Picker("Camera", selection: $camera) {
                        Text("Mọi camera").tag("")
                        ForEach(unique(\.cameraId)) { Text($0.cameraName).tag($0.cameraId) }
                    }
                    Picker("Loại", selection: $kind) {
                        Text("Mọi sự kiện").tag("")
                        ForEach(unique(\.kind)) { Label($0.label, systemImage: $0.symbol).tag($0.kind) }
                    }
                }
            }
            .refreshable { await load() }
            .onAppear { Task { await load() } }
            .errorAlert($error)
        }
    }

    private func unique(_ key: KeyPath<CameraEvent, String>) -> [CameraEvent] {
        var seen = Set<String>()
        return (events ?? []).filter { seen.insert($0[keyPath: key]).inserted }
    }

    private func load() async {
        do {
            events = try await api.get("/api/events")
            reachedEnd = false
        } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func more() async {
        guard !reachedEnd, let last = events?.last, let older: [CameraEvent] = try? await api.get("/api/events?before=\(last.id)") else { return }
        reachedEnd = older.isEmpty
        guard events?.last?.id == last.id else { return }
        events? += older
    }
}
