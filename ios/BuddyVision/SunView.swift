import SwiftUI

/// The sun hours of places drawn on this camera, and the rain reminders that use it.
struct WeatherSection: View {
    let api: API
    var camera: Camera
    var moves: Bool // the camera can turn, which starts the learning again
    var sun: Sun
    var cameras: [Camera]
    var rain: [Watch]
    var changed: (Sun) -> Void
    var reload: () async -> Void
    @Environment(Session.self) private var session
    @State private var drawing = false
    @State private var editing: Watch?

    var body: some View {
        Section("Thời tiết hôm nay") {
            if sun.areas.isEmpty {
                Text("Vẽ chỗ phơi đồ, chỗ để xe hoặc chậu cây trên hình. Sau vài ngày nắng, Buddy Vision cho biết chỗ đó có nắng lúc nào.").foregroundStyle(Color.muted)
            }
            ForEach(sun.areas.indices, id: \.self) { i in
                VStack(alignment: .leading, spacing: 6) {
                    Text(sun.areas[i].name).font(.headline)
                    Text(sun.areas[i].text).font(.subheadline).foregroundStyle(Color.muted)
                    if sun.days >= Sun.needed { SunBar(hours: sun.areas[i].hours, minute: sun.minute) }
                }
                .padding(.vertical, 4)
            }
            if session.role == .admin {
                Button("Vẽ vùng", systemImage: "square.dashed") { drawing = true }
                    .sheet(isPresented: $drawing) { SunEditor(api: api, camera: camera, moves: moves, areas: sun.areas, saved: changed) }
            }
            ForEach(rain) { watch in
                HStack {
                    Image(systemName: Watch.symbol(watch.kind)).foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
                    VStack(alignment: .leading) {
                        Text(watch.name).font(.headline)
                        Text(watch.enabled ? watch.summary : "Đang tắt").fixedSize(horizontal: false, vertical: true).font(.subheadline).foregroundStyle(Color.muted)
                    }
                    Spacer()
                    if session.role == .admin {
                        Button("Sửa lời nhắc \(watch.name)", systemImage: "pencil") { editing = watch }
                            .labelStyle(.iconOnly).buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44)
                    }
                }
            }
            if rain.isEmpty, session.role == .admin {
                Button("Nhắc khi mưa mà đồ còn phơi", systemImage: "cloud.rain") {
                    editing = Watch(kind: "laundry", cameraId: camera.id, fromCameraId: "", from: "08:00", to: "18:00")
                }
                .disabled(cameras.isEmpty)
            }
        }
        .sheet(item: $editing, onDismiss: { Task { await reload() } }) { WatchForm(api: api, cameras: cameras, watch: $0) }
    }
}

/// From six in the morning to six in the evening.
private struct SunBar: View {
    var hours: [SunArea.Hours]
    var minute: Int

    var body: some View {
        VStack(spacing: 4) {
            GeometryReader { box in
                ZStack(alignment: .topLeading) {
                    RoundedRectangle(cornerRadius: 8).fill(Color(.tertiarySystemFill))
                    ForEach(hours, id: \.from) { part in
                        Rectangle().fill(Color.alert)
                            .frame(width: max(0, share(part.to) - share(part.from)) * box.size.width).offset(x: share(part.from) * box.size.width)
                    }
                }
                .clipShape(.rect(cornerRadius: 8))
                if minute >= 360, minute <= 1080 {
                    Capsule().fill(.primary).frame(width: 3, height: box.size.height + 8).offset(x: share(minute) * box.size.width - 1.5, y: -4)
                }
            }
            .frame(height: 24)
            HStack {
                ForEach([6, 9, 12, 15, 18], id: \.self) { hour in
                    if hour > 6 { Spacer() }
                    Text("\(hour)h")
                }
            }
            .font(.caption).monospacedDigit().foregroundStyle(Color.muted)
        }
        .accessibilityElement()
        .accessibilityLabel(hours.isEmpty ? "Không có giờ nắng" : "Thường có nắng " + hours.map { "từ \(clock($0.from)) đến \(clock($0.to))" }.joined(separator: ", "))
    }

    private func share(_ minute: Int) -> CGFloat { min(max(CGFloat(minute - 360) / 720, 0), 1) }
    private func clock(_ minute: Int) -> String { "\(minute / 60):" + (minute % 60 < 10 ? "0" : "") + "\(minute % 60)" }
}

nonisolated struct SunDraft: Codable {
    var areas: [SunArea]
    var relearn: Bool
}

/// Up to three boxes on the camera's picture: a drag moves one, a drag on its corner resizes it.
struct SunEditor: View {
    let api: API
    var camera: Camera
    var moves: Bool
    @State var areas: [SunArea]
    var saved: (Sun) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var picture: UIImage?
    @State private var known = false // something was drawn before
    @State private var relearn = false
    @State private var saving = false
    @State private var from: SunArea? // the box as it was when the drag began
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                board.padding()
                SoftForm {
                    Section {
                        ForEach(areas.indices, id: \.self) { i in
                            HStack {
                                TextField("Tên vùng", text: name(i))
                                Button("Xoá vùng \(areas[i].name)", systemImage: "trash", role: .destructive) { areas.remove(at: i) }
                                    .labelStyle(.iconOnly).buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44)
                            }
                        }
                        if areas.count < 3 { Button("Thêm vùng", systemImage: "plus") { add() } }
                    } footer: {
                        Text("Kéo khung tới chỗ cần xem nắng, kéo góc để đổi cỡ." + (moves ? " Mỗi lần xoay camera này, việc học bắt đầu lại từ đầu." : ""))
                    }
                    Section {
                        if known { Toggle("Camera đã đổi hướng, học lại từ đầu", isOn: $relearn) }
                    } footer: {
                        Text("Buddy Vision giữ một hình xám rất nhỏ mỗi 5 phút ban ngày, tự xoá sau 14 ngày.")
                    }
                }
            }
            .background(Color.page)
            .navigationTitle("Vẽ vùng nắng")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Lưu") { save() }.disabled(saving || picture == nil || areas.contains { $0.name.trimmingCharacters(in: .whitespaces).isEmpty })
                }
            }
        }
        .interactiveDismissDisabled()
        .task {
            known = !areas.isEmpty
            if areas.isEmpty { add() }
            do {
                picture = UIImage(data: try await api.data("GET", "/api/cameras/\(camera.id)/snapshot?small"))
                if picture == nil { throw APIError(code: "camera", message: "Không đọc được ảnh từ camera.") }
            } catch where !error.isCancellation { self.error = error } catch {}
        }
        .errorAlert($error)
    }

    @ViewBuilder
    private var board: some View {
        if let picture {
            Image(uiImage: picture).resizable().aspectRatio(contentMode: .fit)
                .accessibilityLabel("Ảnh mới nhất từ \(camera.name)")
                .overlay {
                    GeometryReader { frame in
                        ForEach(areas.indices, id: \.self) { i in box(i, in: frame.size) }
                    }
                    .coordinateSpace(.named("sun"))
                }
                .clipShape(.rect(cornerRadius: 14))
        } else {
            RoundedRectangle(cornerRadius: 14).fill(Color(.tertiarySystemFill)).aspectRatio(16 / 9, contentMode: .fit)
                .overlay { if error == nil { ProgressView() } else { Label("Chưa lấy được hình từ camera", systemImage: "wifi.slash").foregroundStyle(Color.muted) } }
        }
    }

    private func box(_ i: Int, in size: CGSize) -> some View {
        let area = areas[i]
        return RoundedRectangle(cornerRadius: 8).fill(Color.alert.opacity(0.35))
            .strokeBorder(.white, lineWidth: 2)
            .overlay(alignment: .topLeading) {
                Text(area.name).font(.caption.weight(.semibold)).lineLimit(1).foregroundStyle(.white)
                    .padding(.horizontal, 6).padding(.vertical, 1).background(.black.opacity(0.68), in: .rect(cornerRadius: 6))
            }
            .contentShape(.rect)
            .highPriorityGesture(drag(i, in: size, resize: false))
            .overlay(alignment: .bottomTrailing) {
                Diamond().fill(.white).frame(width: 18, height: 18).shadow(radius: 1)
                    .frame(width: 44, height: 44).contentShape(.rect)
                    .highPriorityGesture(drag(i, in: size, resize: true))
                    .offset(x: 14, y: 14)
            }
            .accessibilityElement()
            .accessibilityLabel("Vùng \(area.name)")
            .accessibilityActions {
                Button("Sang trái") { change(i, -0.05, 0) }
                Button("Sang phải") { change(i, 0.05, 0) }
                Button("Lên") { change(i, 0, -0.05) }
                Button("Xuống") { change(i, 0, 0.05) }
                Button("Rộng hơn") { change(i, 0.05, 0, resize: true) }
                Button("Hẹp hơn") { change(i, -0.05, 0, resize: true) }
                Button("Cao hơn") { change(i, 0, 0.05, resize: true) }
                Button("Thấp hơn") { change(i, 0, -0.05, resize: true) }
            }
            .frame(width: area.w * size.width, height: area.h * size.height)
            .offset(x: area.x * size.width, y: area.y * size.height)
    }

    private func drag(_ i: Int, in size: CGSize, resize: Bool) -> some Gesture {
        DragGesture(minimumDistance: 1, coordinateSpace: .named("sun"))
            .onChanged { value in
                guard areas.indices.contains(i) else { return }
                let start = from ?? areas[i]
                from = start
                areas[i] = moved(start, value.translation.width / size.width, value.translation.height / size.height, resize: resize)
            }
            .onEnded { _ in from = nil }
    }

    private func change(_ i: Int, _ x: Double, _ y: Double, resize: Bool = false) {
        areas[i] = moved(areas[i], x, y, resize: resize)
    }

    private func moved(_ area: SunArea, _ x: Double, _ y: Double, resize: Bool) -> SunArea {
        var area = area
        if resize {
            area.w = min(max(area.w + x, 0.05), 1 - area.x)
            area.h = min(max(area.h + y, 0.05), 1 - area.y)
        } else {
            area.x = min(max(area.x + x, 0), 1 - area.w)
            area.y = min(max(area.y + y, 0), 1 - area.h)
        }
        return area
    }

    /// Not a plain subscript: a row that is being removed may ask for its text once more.
    private func name(_ i: Int) -> Binding<String> {
        Binding(get: { areas.indices.contains(i) ? areas[i].name : "" }, set: { if areas.indices.contains(i) { areas[i].name = String($0.prefix(40)) } })
    }

    private func add() {
        areas.append(SunArea(name: ["Dây phơi", "Chỗ để xe", "Chậu cây"].first { name in !areas.contains { $0.name == name } } ?? ""))
    }

    private func save() {
        saving = true
        Task {
            defer { saving = false }
            do {
                saved(try await api.send("PUT", "/api/cameras/\(camera.id)/sun", SunDraft(areas: areas, relearn: relearn)))
                dismiss()
            } catch where !error.isCancellation { self.error = error } catch {}
        }
    }
}
