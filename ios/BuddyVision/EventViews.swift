import SwiftUI

extension [CameraEvent] {
    /// Every camera of one visit, in the order they saw it.
    var places: String {
        var names: [String] = []
        for event in reversed() where !names.contains(event.cameraName) { names.append(event.cameraName) }
        return names.joined(separator: ", ")
    }

    /// The same thing seen again by one camera is one row, and so are people seen by several cameras within minutes.
    /// No row covers more than ten minutes. A camera that comes up again starts a new row, so a busy hour never hides who was at the gate.
    var grouped: [[CameraEvent]] {
        reduce(into: []) { groups, event in
            if let group = groups.last, let before = group.last, before.kind == event.kind,
               group[0].at - event.at < 600, before.cameraId == event.cameraId
               || event.kind == "person" && before.at - event.at < 180 && !group.contains(where: { $0.cameraId == event.cameraId }) {
                groups[groups.count - 1].append(event)
            } else {
                groups.append([event])
            }
        }
    }
}

/// One thing a camera saw. Tapping it opens the picture from that moment.
struct EventRow: View {
    let api: API
    var group: [CameraEvent]
    var showsCamera = true
    var open: (CameraEvent) -> Void

    var body: some View {
        let event = group[0]
        Button { open(event) } label: {
            HStack(spacing: 12) {
                EventPicture(api: api, event: event).frame(width: 80, height: 45).clipShape(.rect(cornerRadius: 8))
                VStack(alignment: .leading) {
                    Text(event.label).fontWeight(.semibold)
                    if let names = event.names { Text(names).font(.subheadline) }
                    if showsCamera { Text(group.places).font(.subheadline).foregroundStyle(Color.muted) }
                    if group.count > 1, let first = group.last {
                        Text("\(group.count) lần từ \(first.date.formatted(date: .omitted, time: .shortened))").font(.subheadline).foregroundStyle(Color.muted)
                    }
                    if event.late == true { Text("Gửi bù sau khi mất mạng").font(.subheadline).foregroundStyle(Color.muted) }
                }
                .multilineTextAlignment(.leading)
                Spacer()
                Text(event.date, format: .dateTime.hour().minute()).monospacedDigit().foregroundStyle(Color.muted)
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityHint("Xem ảnh lúc đó")
    }
}

struct EventPicture: View {
    let api: API
    var event: CameraEvent
    var found: (UIImage?) -> Void = { _ in }
    @State private var image: UIImage?

    var body: some View {
        Color(.tertiarySystemFill)
            .overlay {
                if let image { Image(uiImage: image).resizable().scaledToFill() } else { Image(systemName: event.symbol).foregroundStyle(.tint) }
            }
            .clipped()
            .accessibilityHidden(true)
            .task(id: event.id) {
                image = nil
                found(nil)
                if event.picture == true, let data = try? await api.data("GET", "/api/events/\(event.id)/picture") {
                    image = UIImage(data: data)
                    found(image)
                }
            }
    }
}

/// What the camera saw at that moment, with the events before and after it.
struct EventDetail: View {
    let api: API
    @State var events: [CameraEvent]
    @State var event: CameraEvent
    var changed: (CameraEvent) -> Void = { _ in }
    var watch: (String) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var picture: UIImage?
    @State private var replay: Replaying?
    @State private var error: Error?

    var body: some View {
        let at = events.firstIndex { $0.id == event.id } ?? 0
        let visit = Array((events.grouped.first { $0.contains { $0.id == event.id } } ?? []).reversed())
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    EventPicture(api: api, event: event, found: { picture = $0 }).aspectRatio(16 / 9, contentMode: .fit).clipShape(.rect(cornerRadius: 18))
                    VStack(alignment: .leading, spacing: 4) {
                        Text("\(event.label) ở \(event.cameraName)").font(.title2.bold())
                        Text(verbatim: "\(event.date.formatted(date: .omitted, time: .shortened)), \(event.date.formatted(.dateTime.weekday(.wide).day().month()))").foregroundStyle(Color.muted)
                        if event.onlyMe == true { Text("Chỉ có người đánh dấu Tôi, nên app không gửi cảnh báo có người.").foregroundStyle(Color.muted) }
                        if event.late == true { Text("Gửi bù sau khi mất mạng").foregroundStyle(Color.muted) }
                        if event.picture != true { Text("Camera chưa gửi ảnh cho sự kiện này.").foregroundStyle(Color.muted) }
                    }
                    .accessibilityElement(children: .combine)
                    EventNames(api: api, event: $event)
                    if visit.count > 1 {
                        ScrollView(.horizontal) {
                            HStack {
                                ForEach(visit) { moment in
                                    Button { event = moment } label: {
                                        VStack(spacing: 4) {
                                            EventPicture(api: api, event: moment).frame(width: 96, height: 54).clipShape(.rect(cornerRadius: 8))
                                                .overlay { if moment.id == event.id { RoundedRectangle(cornerRadius: 8).strokeBorder(.tint, lineWidth: 3) } }
                                            Text(moment.date, format: .dateTime.hour().minute()).font(.caption).monospacedDigit()
                                            if Set(visit.map(\.cameraId)).count > 1 { Text(moment.cameraName).font(.caption).foregroundStyle(Color.muted).lineLimit(1) }
                                        }
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel("\(moment.date.formatted(date: .omitted, time: .shortened)), \(moment.cameraName)")
                                    .accessibilityAddTraits(moment.id == event.id ? .isSelected : [])
                                }
                            }
                            .scrollTargetLayout()
                        }
                        .scrollPosition(id: .constant(event.id), anchor: .center)
                        .scrollIndicators(.hidden)
                    }
                    HStack(spacing: 12) {
                        Button { event = events[at + 1] } label: { Label("Trước đó", systemImage: "chevron.left").frame(maxWidth: .infinity, minHeight: 34) }
                            .disabled(at + 1 >= events.count)
                        Button { event = events[at - 1] } label: { HStack { Text("Sau đó"); Image(systemName: "chevron.right") }.frame(maxWidth: .infinity, minHeight: 34) }
                            .disabled(at == 0)
                    }
                    .buttonStyle(.bordered)
                }
                .padding()
            }
            .safeAreaInset(edge: .bottom) {
                HStack(spacing: 12) {
                    Button { dismiss(); watch(event.cameraId) } label: { Label("Xem trực tiếp", systemImage: "web.camera").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
                    Button(action: play) { Label("Xem đoạn này", systemImage: "play.fill").frame(maxWidth: .infinity, minHeight: 34) }.prominent()
                }
                    .padding(.horizontal).padding(.vertical, 10)
                    .background(Color.page)
            }
            .background(Color.page)
            .navigationTitle("Sự kiện")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if let picture {
                    let image = Image(uiImage: picture), title = "\(event.label), \(event.cameraName)"
                    ToolbarItem { ShareLink("Chia sẻ ảnh", item: image, preview: SharePreview(title, image: image)) }
                }
                ToolbarItem { Button("Xong") { dismiss() } }
            }
            .errorAlert($error)
        }
        .replays($replay, api: api) { dismiss(); watch($0.id) }
        .onChange(of: event.labels) {
            guard let i = events.firstIndex(where: { $0.id == event.id }), events[i].labels != event.labels else { return } // only another event was opened
            events[i] = event
            changed(event)
        }
        .presentationDetents([.large])
    }

    private func play() {
        Task {
            do {
                let cameras: [Camera] = try await api.get("/api/cameras")
                guard let camera = cameras.first(where: { $0.id == event.cameraId }) else { throw APIError(code: "gone", message: tr("Camera này không còn nữa.")) }
                replay = Replaying(camera: camera, from: event.at - 10)
            } catch { self.error = error }
        }
    }
}
