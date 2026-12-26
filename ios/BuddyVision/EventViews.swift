import SwiftUI

extension [CameraEvent] {
    /// The cameras of one visit in the order they saw it, at most the last three.
    var path: String {
        var stops: [String] = []
        for event in reversed() where event.cameraName != stops.last { stops.append(event.cameraName) }
        return (stops.count > 3 ? ["…"] + stops.suffix(3) : stops).joined(separator: " → ")
    }

    /// The same thing seen again by one camera is one row, and so is a person walking from camera to camera.
    var grouped: [[CameraEvent]] {
        reduce(into: []) { groups, event in
            if let last = groups.last?.last, last.kind == event.kind,
               last.cameraId == event.cameraId ? last.at - event.at < 600 : event.kind == "person" && last.at - event.at < 180 {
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
                    if showsCamera { Text(group.path).font(.subheadline).foregroundStyle(Color.muted) }
                    if group.count > 1, let first = group.last {
                        Text("\(group.count) lần từ \(first.date.formatted(date: .omitted, time: .shortened))").font(.subheadline).foregroundStyle(Color.muted)
                    }
                }
                .multilineTextAlignment(.leading)
                Spacer()
                Text(event.date, format: .dateTime.hour().minute()).monospacedDigit().foregroundStyle(Color.muted)
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isButton)
        .accessibilityHint("Xem ảnh lúc đó")
    }
}

struct EventPicture: View {
    let api: API
    var event: CameraEvent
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
                if event.picture == true, let data = try? await api.data("GET", "/api/events/\(event.id)/picture") { image = UIImage(data: data) }
            }
    }
}

/// What the camera saw at that moment, with the events before and after it.
struct EventDetail: View {
    let api: API
    var events: [CameraEvent]
    @State var event: CameraEvent
    var watch: (String) -> Void
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let at = events.firstIndex { $0.id == event.id } ?? 0
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    EventPicture(api: api, event: event).aspectRatio(16 / 9, contentMode: .fit).clipShape(.rect(cornerRadius: 18))
                    VStack(alignment: .leading, spacing: 4) {
                        Text("\(event.label) ở \(event.cameraName)").font(.title2.bold())
                        Text(event.date.formatted(.dateTime.hour().minute().weekday(.wide).day().month())).foregroundStyle(Color.muted)
                        if event.picture != true { Text("Camera chưa gửi ảnh cho sự kiện này.").foregroundStyle(Color.muted) }
                    }
                    .accessibilityElement(children: .combine)
                    HStack {
                        Button { event = events[at + 1] } label: { Label("Trước đó", systemImage: "chevron.left").frame(maxWidth: .infinity, minHeight: 34) }
                            .disabled(at + 1 >= events.count)
                        Button { event = events[at - 1] } label: { Label("Sau đó", systemImage: "chevron.right").frame(maxWidth: .infinity, minHeight: 34) }
                            .disabled(at == 0)
                    }
                    .buttonStyle(.bordered)
                    Button { dismiss(); watch(event.cameraId) } label: { Label("Xem trực tiếp", systemImage: "web.camera").frame(maxWidth: .infinity, minHeight: 34) }
                        .prominent()
                }
                .padding()
            }
            .navigationTitle("Sự kiện")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { Button("Xong") { dismiss() } }
        }
        .presentationDetents([.fraction(0.72), .large])
    }
}
