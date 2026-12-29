import SwiftUI

/// Sun and rain today at one camera. Everything about it is set in Tự động hoá.
struct WeatherSection: View {
    let api: API
    var sun: Sun
    var rain: [Watch]? // nil until the server has answered
    @Environment(Session.self) private var session

    var body: some View {
        Section {
            SunAreas(sun: sun)
            ForEach(rain ?? []) { watch in
                Label {
                    Text(watch.name).font(.headline)
                    Text(watch.enabled ? watch.summary : tr("Đang tắt")).fixedSize(horizontal: false, vertical: true)
                } icon: { Image(systemName: Watch.symbol(watch.kind)) }
            }
            if session.role == .admin { NavigationLink("Sửa trong Tự động hoá") { SettingsPage(api: api, now: .weather) } }
        } header: { TipHeader("Thời tiết hôm nay", "weather") }
    }
}

/// The places drawn for the sun on one camera: what is known now, and the usual hours.
private struct SunAreas: View {
    var sun: Sun

    var body: some View {
        ForEach(sun.areas.indices, id: \.self) { i in
            VStack(alignment: .leading, spacing: 6) {
                Text(sun.areas[i].name).font(.headline)
                Text(sun.areas[i].text).font(.subheadline).foregroundStyle(Color.muted)
                if !sun.areas[i].hours.isEmpty { SunBar(hours: sun.areas[i].hours, minute: sun.minute) }
            }
            .padding(.vertical, 4)
        }
    }
}

/// Every rain reminder and every place drawn for the sun. Flows can wait for both.
struct WeatherView: View {
    private struct Drawing: Identifiable { var camera: Camera; var sun: Sun; var moves: Bool; var id: String { camera.id } }

    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera] = []
    @State private var gadgets: [Gadget] = []
    @State private var rains: [Watch]? // nil until the server has answered
    @State private var suns: [String: Sun] = [:] // by camera, only those with something drawn
    @State private var editing: Watch?
    @State private var drawing: Drawing?
    @State private var opening = false
    @State private var error: Error?

    var body: some View {
        let dry = cameras.filter { $0.environment != "indoor" }, free = dry.filter { suns[$0.id] == nil }, admin = session.role == .admin
        SoftList {
            if let rains {
                if admin, dry.isEmpty { Section { Text(tr("Chưa có camera ngoài trời nào.") + " " + tr("Xếp ở trang Camera") + ".") } }
                Section {
                    ForEach(rains) { WatchRow(api: api, watch: $0, gadgets: gadgets, error: $error, edit: { editing = $0 }, done: load) }
                    if rains.isEmpty { Text("Nhắc cả nhà khi có vẻ đang mưa mà đồ còn phơi. Tính năng này cần dịch vụ AI.").foregroundStyle(Color.muted) }
                    if admin, let first = dry.first {
                        Button("Nhắc khi mưa", systemImage: "cloud.rain") { editing = Watch(kind: "laundry", cameraId: first.id, fromCameraId: "", from: "08:00", to: "18:00") }
                    }
                } header: { Text("Mưa") }
                Section {
                    ForEach(cameras.filter { suns[$0.id] != nil }) { camera in
                        HStack {
                            Label(camera.name, systemImage: "web.camera")
                            Spacer()
                            if admin { Button { draw(camera) } label: { Label("Sửa vùng nắng ở \(camera.name)", systemImage: "pencil").labelStyle(.iconOnly).frame(width: 44, height: 44) }.buttonStyle(.borderless).disabled(opening) }
                        }
                        if let sun = suns[camera.id] { SunAreas(sun: sun) }
                    }
                    if suns.isEmpty { Text("Vẽ chỗ phơi đồ, chỗ để xe hoặc chậu cây trên hình. Sau vài ngày nắng, Buddy Vision cho biết chỗ đó có nắng lúc nào.").foregroundStyle(Color.muted) }
                    if admin, free.count == 1 { Button("Vẽ vùng", systemImage: "square.dashed") { draw(free[0]) }.disabled(opening) } else if admin, !free.isEmpty {
                        Menu { Section("Vẽ trên camera nào?") { ForEach(free) { camera in Button(camera.name) { draw(camera) } } } } label: { Label("Vẽ vùng", systemImage: "square.dashed").frame(maxWidth: .infinity, minHeight: 30, alignment: .leading) }.disabled(opening)
                    }
                } header: { Text("Nắng") } footer: { Text("Camera ngoài trời nhận ra mưa và nắng. Luồng dùng được cả hai trong ô Khi, khối Nắng mưa.") }
            } else { LoadingOrRetry { await load() } }
        }
        .navigationTitle("Thời tiết hôm nay").navigationBarTitleDisplayMode(.inline).tip("weather")
        .sheet(item: $editing, onDismiss: { Task { await load() } }) { WatchForm(api: api, cameras: cameras, gadgets: gadgets, watch: $0) }
        .sheet(item: $drawing) { one in SunEditor(api: api, camera: one.camera, moves: one.moves, areas: one.sun.areas) { suns[one.id] = $0.areas.isEmpty ? nil : $0 } }
        .task { await load() }
        .errorAlert($error)
    }

    /// What is drawn there, and whether it can turn away from it, is asked anew.
    private func draw(_ camera: Camera) {
        opening = true
        Task {
            defer { opening = false }
            do {
                let sun: Sun = try await api.get("/api/cameras/\(camera.id)/sun"), detail: CameraDetail? = try? await api.get("/api/cameras/\(camera.id)")
                drawing = Drawing(camera: camera, sun: sun, moves: detail?.panTilt == true || detail?.zoom == true)
            } catch where !error.isCancellation { self.error = error } catch {}
        }
    }

    private func load() async {
        do {
            cameras = session.layout.sorted(try await api.get("/api/cameras"))
            gadgets = (try? await api.get("/api/gadgets")) ?? gadgets
            let watches: [Watch] = try await api.get("/api/watches")
            var drawn: Set<String>
            do { let spots: [Flow.Spot] = try await api.get("/api/weather"); drawn = Set(spots.filter { $0.kind == "sun" }.map(\.cameraId)) }
            catch let error as APIError where error.code == "server" { drawn = Set(cameras.filter { $0.environment != "indoor" }.map(\.id)) } // an older server doesn't tell
            var found: [String: Sun] = [:]
            for id in drawn { let sun: Sun = try await api.get("/api/cameras/\(id)/sun"); if !sun.areas.isEmpty { found[id] = sun } }
            (suns, rains) = (found, watches.filter { $0.kind == "laundry" })
        } catch where !error.isCancellation { self.error = error } catch {}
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
        .accessibilityLabel(tr("Thường có nắng") + " " + hours.map { tr("từ \(clock($0.from)) đến \(clock($0.to))") }.joined(separator: ", "))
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
    @Environment(Session.self) private var session
    @State private var original: [SunArea]?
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
                        ForEach(Array(areas.enumerated()), id: \.offset) { i, area in
                            HStack {
                                TextField("Tên vùng", text: name(i))
                                Button(role: .destructive) { areas.remove(at: i) } label: { Label("Xoá vùng \(area.name)", systemImage: "trash").labelStyle(.iconOnly).frame(minWidth: 44, minHeight: 44).contentShape(.rect) }
                                    .buttonStyle(.borderless)
                            }
                        }
                        if areas.count < 3 { Button("Thêm vùng", systemImage: "plus") { add() } }
                    } footer: {
                        Text(tr("Kéo khung tới chỗ cần xem nắng, kéo góc để đổi cỡ.") + (moves ? tr(" Mỗi lần xoay camera này, việc học bắt đầu lại từ đầu.") : ""))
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
                ToolbarItem(placement: .confirmationAction) {
                    SaveButton(busy: saving) { save() }.disabled(picture == nil || areas.contains { $0.name.trimmingCharacters(in: .whitespaces).isEmpty })
                }
            }
            .cancels(original != nil && areas != original || relearn, busy: saving)
        }
        .tint(session.accent) // not the colour of the row that opened it
        .interactiveDismissDisabled() // a drag on the picture must not pull the page down
        .task {
            known = !areas.isEmpty
            if areas.isEmpty { add() }
            original = areas
            do {
                picture = UIImage(data: try await api.data("GET", "/api/cameras/\(camera.id)/snapshot?small"))
                if picture == nil { throw APIError(code: "camera", message: tr("Không đọc được ảnh từ camera.")) }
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
                        ForEach(Array(areas.enumerated()), id: \.offset) { i, area in box(i, area, in: frame.size) }
                    }
                    .coordinateSpace(.named("sun"))
                }
                .clipShape(.rect(cornerRadius: 14))
        } else {
            RoundedRectangle(cornerRadius: 14).fill(Color(.tertiarySystemFill)).aspectRatio(16 / 9, contentMode: .fit)
                .overlay { if error == nil { ProgressView() } else { Label("Chưa lấy được hình từ camera", systemImage: "wifi.slash").foregroundStyle(Color.muted) } }
        }
    }

    private func box(_ i: Int, _ area: SunArea, in size: CGSize) -> some View {
        RoundedRectangle(cornerRadius: 8).fill(Color.alert.opacity(0.35))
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
        areas.append(SunArea(name: [tr("Dây phơi"), tr("Chỗ để xe"), tr("Chậu cây")].first { name in !areas.contains { $0.name == name } } ?? ""))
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
