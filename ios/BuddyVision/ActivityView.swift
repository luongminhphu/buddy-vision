import SwiftUI

/// Who is signed in now, and what people did in the last 90 days. Only for admins.
struct ActivityView: View {
    let api: API
    @State private var present: [Presence] = []
    @State private var history: [Activity]?
    @State private var people: [User] = []
    @State private var noPeople = false
    @State private var who = 0
    @State private var kind = ""
    @State private var failed: String?
    @State private var loading = false
    @State private var away = false // who is signed in could not be asked just now
    @State private var until: Date? // the last day to show
    @State private var reachedEnd = false
    @State private var error: Error?

    var body: some View {
        SoftList {
            if !present.isEmpty {
                Section {
                    if away { Label("Mất liên lạc với máy chủ. Đang thử lại.", systemImage: "wifi.slash") }
                    ForEach(present) { person in
                        Label {
                            Text(person.name)
                            Text([doing(person), person.devices > 1 ? tr("\(person.devices) thiết bị") : nil].compactMap(\.self).joined(separator: ", "))
                        } icon: { Image(systemName: person.watching.isEmpty ? person.active ? "iphone" : "moon" : "eye") }
                    }
                } header: { TipHeader("Đang đăng nhập", "watching") }
            }
            Section {
                Picker("Lọc theo người", selection: $who) {
                    Text("Mọi người").tag(0)
                    ForEach(people) { Text($0.name).tag($0.id) }
                }
                if noPeople { RetryRow(text: "Chưa tải được danh sách người") { await loadPeople() } }
                Picker("Lọc theo loại", selection: $kind) {
                    Text("Mọi hoạt động").tag("")
                    Text("Lượt đăng nhập").tag("signin")
                    Text("Xem trực tiếp").tag("watch")
                    Text("Xem lại").tag("replay")
                    Text("Thay đổi").tag("change")
                }
                if let until {
                    DatePicker("Đến ngày", selection: Binding(get: { until }, set: { self.until = $0 }), in: ...Date(), displayedComponents: .date)
                    Button("Bỏ lọc theo ngày") { self.until = nil }
                } else {
                    Button("Xem đến một ngày", systemImage: "calendar") { until = Date() }
                }
                if history == nil {
                    if let failed {
                        Label(failed, systemImage: "wifi.slash")
                        Button("Thử lại") { Task { await load() } }
                    } else { ProgressView().frame(maxWidth: .infinity) }
                }
                if history?.isEmpty == true { Text("Chưa có hoạt động nào.").foregroundStyle(Color.muted) }
            } header: { TipHeader("Lịch sử hoạt động", "past") }
            ForEach(days, id: \.0) { day, list in
                Section(dayName(day)) {
                    ForEach(list) { row($0) }
                }
            }
            if history?.isEmpty == false, !reachedEnd {
                Button { Task { await load(older: true) } } label: { if loading { ProgressView() } else { Text("Xem cũ hơn") } }.disabled(loading)
            }
        }
        .navigationTitle("Nhật ký hoạt động").navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .task { await loadPeople() }
        .task(id: filter) {
            (history, failed, reachedEnd) = (nil, nil, false)
            await load()
        }
        .task {
            while !Task.isCancelled {
                do { present = try await api.get("/api/presence"); away = false } catch { away = !error.isCancellation }
                try? await Task.sleep(for: .seconds(5))
            }
        }
        .errorAlert($error)
    }

    private var filter: String { "\(who)#\(kind)#\(until.map { Calendar.current.startOfDay(for: $0).timeIntervalSince1970 } ?? 0)" }

    private var days: [(Date, [Activity])] {
        Dictionary(grouping: history ?? []) { Calendar.current.startOfDay(for: $0.date) }.sorted { $0.key > $1.key }.map { ($0.key, $0.value) }
    }

    private func row(_ item: Activity) -> some View {
        Label {
            HStack(alignment: .firstTextBaseline) {
                Text(item.about.isEmpty ? item.text : "\(item.text): \(item.about)")
                Spacer()
                Text(item.date, format: .dateTime.hour().minute()).font(.subheadline).foregroundStyle(Color.muted)
            }
            Text(item.minutes > 0 ? tr("\(item.name), \(item.minutes) phút") : item.name)
        } icon: { Image(systemName: ["signin": "key", "watch": "eye", "replay": "clock.arrow.circlepath", "diagnose": "stethoscope"][item.kind] ?? "pencil") }
        .accessibilityElement(children: .combine)
    }

    private func doing(_ person: Presence) -> String {
        if !person.watching.isEmpty {
            return tr("Đang xem \(person.watching.map { $0.recording ? tr("\($0.cameraName) (bản ghi)") : $0.cameraName }.formatted())")
        }
        return person.active ? tr("Đang mở, không xem camera nào") : tr("Hoạt động gần nhất \(ago(person.lastSeen))")
    }

    private func loadPeople() async {
        do { people = try await api.get("/api/users"); noPeople = false } catch { noPeople = !error.isCancellation }
    }

    private func load(older: Bool = false) async {
        let asked = filter, last = older ? history?.last?.id : nil
        var parts = URLComponents()
        parts.path = "/api/activity"
        let end = until.flatMap { Calendar.current.date(byAdding: .day, value: 1, to: Calendar.current.startOfDay(for: $0)) }.map { Int($0.timeIntervalSince1970) }
        let items = [kind.isEmpty ? nil : URLQueryItem(name: "kind", value: kind), end.map { URLQueryItem(name: "until", value: String($0)) }, who == 0 ? nil : URLQueryItem(name: "user", value: String(who)), last.map { URLQueryItem(name: "before", value: String($0)) }].compactMap(\.self)
        parts.queryItems = items.isEmpty ? nil : items
        if older { loading = true }
        defer { loading = false }
        do {
            let got: [Activity] = try await api.get(parts.string ?? parts.path)
            guard asked == filter, !older || history?.last?.id == last else { return } // another filter was picked, or it was reloaded
            history = older ? (history ?? []) + got : got
            (reachedEnd, failed) = (got.count < 50, nil)
        } catch where !error.isCancellation {
            if history == nil { failed = error.localizedDescription } else { self.error = error }
        } catch {}
    }
}
