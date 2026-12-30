import SwiftUI

struct CamerasView: View {
    let api: API
    @Environment(Session.self) private var session
    @State private var cameras: [Camera]?
    @State private var events: [CameraEvent] = [] // happening now
    @State private var places: [Place] = []
    @State private var place = 0
    @State private var search = ""
    @State private var onlyTrouble = false
    @State private var playing = false // every camera on the screen, in its light picture
    @State private var room = CGSize.zero
    @State private var refreshed = Date()
    @State private var adding = false
    @State private var failed: String?
    @State private var opened: Camera?
    @State private var replay: Replaying?

    /// The cameras of each place in the order of the tree; those without a place come last.
    private var groups: [(Int, [Camera])] {
        let within = places.inside(place)
        let shown = session.layout.sorted(cameras ?? []).filter {
            (search.isEmpty || $0.name.localizedStandardContains(search)) && (!onlyTrouble || $0.fails) && (place == 0 || within.contains($0.placeId ?? 0))
        }
        let known = places.tree.map(\.0.id)
        return (known + [0]).map { id in (id, shown.filter { camera in known.contains(camera.placeId ?? 0) ? camera.placeId == id : id == 0 }) }.filter { !$0.1.isEmpty }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                if cameras != nil, failed != nil {
                    Label("Mất kết nối tới máy chủ. Đang thử lại.", systemImage: "wifi.slash").font(.subheadline)
                        .frame(maxWidth: .infinity, alignment: .leading).padding([.horizontal, .top])
                }
                if !places.isEmpty || session.role == .admin && cameras?.isEmpty == false {
                    HStack {
                        if !places.isEmpty {
                            Menu {
                                PlacePicker(title: tr("Khu vực"), none: tr("Mọi khu vực"), places: places, selection: $place)
                            } label: { Chip(text: place == 0 ? tr("Mọi khu vực") : places.path(place), on: place != 0) }
                        }
                        Spacer(minLength: 0)
                        if session.role == .admin {
                            NavigationLink { PlacesView(api: api) } label: {
                                Label(places.isEmpty ? "Chia khu vực" : "Sửa khu vực", systemImage: "square.3.layers.3d").font(.subheadline.weight(.medium)).frame(minHeight: 44)
                            }
                        }
                    }
                    .padding([.horizontal, .top])
                }
                if (cameras?.count ?? 0) > 1 {
                    HStack {
                        Button { playing.toggle() } label: { Label(playing ? "Dừng tất cả" : "Phát tất cả", systemImage: playing ? "stop.fill" : "play.fill").frame(maxWidth: .infinity, minHeight: 30) }.buttonStyle(.bordered)
                        Tip("play-all")
                    }
                    .padding([.horizontal, .top])
                }
                if playing { wall } else { pictures }
                if place != 0, groups.isEmpty { Text("Chưa có camera nào ở đây.").foregroundStyle(Color.muted).padding(.top, 40) }
            }
            .overlay {
                if cameras == nil {
                    if let failed {
                        ContentUnavailableView {
                            Label("Chưa tải được camera", systemImage: "wifi.slash")
                        } description: { Text(failed) } actions: { Button("Thử lại") { Task { await load() } }.prominent() }
                    } else { ProgressView() }
                }
                if cameras?.isEmpty == true {
                    ContentUnavailableView {
                        Label("Chưa có camera", systemImage: "web.camera")
                    } description: {
                        Text(session.role == .admin ? "Buddy Vision tự tìm camera của mọi hãng trong mạng nhà bạn, hoặc bạn nhập địa chỉ." : "Quản trị viên chưa thêm camera nào.")
                    } actions: {
                        if session.role == .admin { Button("Thêm camera") { adding = true }.prominent() }
                    }
                }
            }
            .onGeometryChange(for: CGSize.self) { $0.size } action: { room = $0 }
            .background(Color.page)
            .navigationTitle("Camera")
            .navigationDestination(for: Camera.self) { CameraView(api: api, camera: $0) }
            .toolbar {
                let bad = (cameras ?? []).filter(\.fails).count
                if bad > 0 || onlyTrouble {
                    ToolbarItem(placement: .topBarLeading) { Toggle("\(bad) đang gặp lỗi", isOn: $onlyTrouble) }
                }
                ToolbarItem(placement: .topBarTrailing) { Tip("cameras") }
                if session.role == .admin {
                    ToolbarItem(placement: .topBarTrailing) { Button("Thêm camera", systemImage: "plus") { adding = true } }
                }
            }
            .sheet(isPresented: $adding, onDismiss: { Task { await load() } }) { AddCamerasView(api: api) }
            .modifier(CameraSearch(on: (cameras?.count ?? 0) > 6, text: $search))
            .refreshable { await load() }
            .task {
                while !Task.isCancelled {
                    await load()
                    try? await Task.sleep(for: .seconds(15))
                }
            }
            .navigationDestination(item: $opened) { CameraView(api: api, camera: $0) }
            .replays($replay, api: api) { opened = $0 }
        }
    }

    private var pictures: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: session.layout.tile == "compact" ? 160 : 300), spacing: 20)], spacing: 20) {
            ForEach(groups, id: \.0) { id, list in
                Section {
                    ForEach(list) { camera in
                        NavigationLink(value: camera) {
                            VStack(alignment: .leading, spacing: 8) {
                                Snapshot(api: api, camera: camera, refreshed: refreshed)
                                CameraCaption(camera: camera, event: events.first { $0.cameraId == camera.id })
                            }
                        }
                        .buttonStyle(.plain)
                        .overlay(alignment: .top) { // on the picture, away from the clock most cameras write on top
                            if session.role != .viewer { Color.clear.aspectRatio(16 / 9, contentMode: .fit).overlay(alignment: .bottomTrailing) { Eye(api: api, camera: camera) { cover in if let i = cameras?.firstIndex(where: { $0.id == camera.id }) { cameras?[i].private = cover } }.padding(6) } }
                        }
                        .contextMenu { Button("Xem lại", systemImage: "clock.arrow.circlepath") { replay = Replaying(camera: camera) } }
                    }
                } header: {
                    if !places.isEmpty {
                        Text(id == 0 ? tr("Chưa xếp khu vực") : places.path(id)).font(.headline)
                            .frame(maxWidth: .infinity, alignment: .leading).accessibilityAddTraits(.isHeader)
                    }
                }
            }
        }
        .padding()
    }

    /// Every camera live in its light picture. Those scrolled away stop until they are back.
    private var wall: some View {
        let shown = groups.flatMap(\.1), (across, tile) = Self.fit(shown.count, in: CGSize(width: room.width - 16, height: room.height - (places.isEmpty && session.role != .admin ? 72 : 136))) // what is above
        return LazyVGrid(columns: Array(repeating: GridItem(.fixed(tile), spacing: 8), count: across), spacing: 8) {
            ForEach(shown) { camera in
                NavigationLink(value: camera) {
                    Group {
                        if camera.fails { Snapshot(api: api, camera: camera, refreshed: refreshed, corners: 0, timed: false) } else { LivePlayer(api: api, camera: camera, profiles: [], small: true) }
                    }
                    .overlay(alignment: .bottomLeading) { CameraName(name: camera.name) }
                    .clipShape(.rect(cornerRadius: 10))
                }
                .buttonStyle(.plain).accessibilityLabel(camera.name)
            }
        }
        .padding(8)
    }

    /// How so many 16:9 pictures get as large as they can with all of them in view. Where they would be too small to tell anything, the page scrolls.
    static func fit(_ count: Int, in room: CGSize, gap: CGFloat = 8, least: CGFloat = 160) -> (across: Int, tile: CGFloat) {
        let ways = (1 ... max(1, count)).map { across in
            let n = CGFloat(across), rows = (CGFloat(count) / n).rounded(.up)
            return (across, min((room.width - gap * (n - 1)) / n, (room.height - gap * (rows - 1)) / max(rows, 1) * 16 / 9).rounded(.down))
        }
        if let best = ways.max(by: { $0.1 < $1.1 }), best.1 >= least { return best }
        let n = max(1, ((room.width + gap) / (least + gap)).rounded(.down))
        return (Int(n), max(1, ((room.width - gap * (n - 1)) / n).rounded(.down)))
    }

    private func load() async {
        do {
            places = (try? await api.get("/api/places")) ?? places
            if place != 0, !places.contains(where: { $0.id == place }) { place = 0 }
            cameras = try await api.get("/api/cameras")
            refreshed = Date()
            failed = nil
            let recent: [CameraEvent] = try await api.get("/api/events")
            events = recent.filter { refreshed.timeIntervalSince($0.date) < HouseScene.activeFor }
        } catch where !error.isCancellation {
            failed = error.localizedDescription // the next try is seconds away
        } catch {}
    }
}

/// Search appears only once there are enough cameras to look for one.
private struct CameraSearch: ViewModifier {
    var on: Bool
    @Binding var text: String

    func body(content: Content) -> some View {
        if on { content.searchable(text: $text, prompt: "Tìm camera") } else { content }
    }
}

/// A camera's name with what is going on there.
struct CameraCaption: View {
    var camera: Camera
    var event: CameraEvent?

    var body: some View {
        HStack {
            Text(camera.name).font(.headline).lineLimit(2)
            Spacer(minLength: 4)
            if let trouble = camera.trouble {
                badge(trouble.label, trouble.symbol, fill: Color(.label), ink: Color(.systemBackground))
            } else if let event {
                badge(event.label, event.symbol, fill: .alert, ink: .black)
            }
        }
        .frame(minHeight: 28)
    }

    private func badge(_ text: String, _ symbol: String, fill: Color, ink: Color) -> some View {
        Label(text, systemImage: symbol).font(.caption.weight(.semibold)).lineLimit(1)
            .padding(.horizontal, 10).padding(.vertical, 4).foregroundStyle(ink).background(fill, in: .capsule)
    }
}

struct Snapshot: View {
    let api: API
    var camera: Camera
    var refreshed: Date
    var corners: CGFloat = 18
    var timed = true // off where the camera's name stands in that corner
    @State private var image: UIImage?
    @State private var taken = Date()
    @State private var problem: String?

    /// The latest picture of each camera, so that coming back to a page shows something at once.
    static var last: [String: (image: UIImage, taken: Date)] = [:]

    var body: some View {
        Color(.tertiarySystemFill)
            .aspectRatio(16 / 9, contentMode: .fit)
            .overlay {
                if let cover = camera.private { CoveredPicture(cover: cover) } else if let image {
                    Image(uiImage: image).resizable().scaledToFill()
                } else if let problem {
                    Label(problem, systemImage: "wifi.slash").font(.caption).foregroundStyle(Color.muted).padding()
                } else {
                    ProgressView()
                }
            }
            .overlay(alignment: .bottomLeading) {
                if timed, image != nil, camera.private == nil { // an old picture says how old it is
                    Text(taken, format: .dateTime.hour().minute()).font(.caption).monospacedDigit().foregroundStyle(.white)
                        .padding(.horizontal, 8).padding(.vertical, 2).background(.black.opacity(0.68), in: .rect(cornerRadius: 8)).padding(8)
                }
            }
            .clipShape(.rect(cornerRadius: corners))
            .accessibilityElement()
            .accessibilityLabel(camera.private.map { ([tr("Đang che riêng tư")] + $0.words).joined(separator: ", ") } ?? problem ?? tr("Ảnh mới nhất từ \(camera.name)"))
            .task(id: [refreshed.description, "\(camera.private?.since ?? 0)"]) {
                if camera.private != nil { (image, Self.last[camera.id]) = (nil, nil); return }
                if image == nil, let last = Self.last[camera.id], last.taken.timeIntervalSinceNow > -600 { (image, taken) = last }
                async let _ = showBefore() // ends with the new picture
                do {
                    let data = try await api.data("GET", "/api/cameras/\(camera.id)/snapshot?small")
                    let small = await UIImage(data: data)?.byPreparingThumbnail(ofSize: CGSize(width: 960, height: 540))
                    if Task.isCancelled { return } // covered meanwhile
                    image = small
                    taken = Date()
                    Self.last[camera.id] = image.map { ($0, taken) }
                    problem = image == nil ? tr("Không đọc được ảnh từ camera.") : nil
                } catch where !error.isCancellation {
                    Self.last[camera.id] = nil
                    image = nil // an old picture must not pass for the current one
                    problem = error.localizedDescription
                } catch {}
            }
    }

    /// The server's last picture, for someone who just opened the app: the camera takes a moment for a new one.
    private func showBefore() async {
        guard image == nil, api.demo == nil else { return }
        var age: Double?
        guard let data = try? await api.data("GET", "/api/cameras/\(camera.id)/snapshot?last", heard: { age = $0.value(forHTTPHeaderField: "X-Picture-Age").flatMap(Double.init) }),
              let age, let before = UIImage(data: data), !Task.isCancelled, image == nil, problem == nil else { return }
        (image, taken) = (before, Date(timeIntervalSinceNow: -age))
    }
}
