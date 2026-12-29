import AVKit
import Network
import SwiftUI

struct CameraView: View {
    let api: API
    @State var camera: Camera
    @State var others: [Camera] = [] // shown small over this one, two at most
    @State var advanced = false
    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @Environment(AppLock.self) private var lock
    @State private var floating = Floating.shared
    @State private var cameras: [Camera] = []
    @State private var places: [Place] = []
    @State private var playback = false
    @State private var found: RewindView.Found? // what Rewind found, to come back to from its recording
    @State private var rewinding = false
    @State private var detail: CameraDetail?
    @State private var events: [CameraEvent] = []
    @State private var eventsFailed = false
    @State private var weatherFailed = false
    @State private var alone = false // the other cameras could not be asked
    @State private var moment: CameraEvent?
    @State private var sun: Sun?
    @State private var rain: [Watch]?
    @State private var reminder: Watch?
    @State private var sorting: Sorts.Change?
    @Environment(\.verticalSizeClass) private var height
    @State private var editing = false
    @State private var removing = false
    @State private var taking = false
    @State private var taken: Taken? // the picture on its way out
    @State private var error: Error?

    var body: some View {
        VStack(spacing: 0) {
            if playback {
                PlaybackView(api: api, camera: camera, from: found.map { $0.search.from - 10 }, results: found == nil ? nil : { rewinding = true }) { (playback, found) = (false, nil) }.id(found?.search.id)
            } else {
                live
            }
        }
        .background(Color.page)
        .navigationTitle(camera.name)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if session.role == .admin {
                Menu("Quản lý camera", systemImage: "ellipsis.circle") {
                    Button("Sửa kết nối", systemImage: "pencil") { editing = true }
                    if camera.environment != nil {
                        if camera.environment == "indoor" {
                            Button("Xếp vào ngoài trời", systemImage: "tree") { sorting = .environments([camera.id: "outdoor"]) }
                        } else {
                            Button("Xếp vào trong nhà", systemImage: "house") { sorting = .environments([camera.id: "indoor"]) }
                        }
                    }
                    Button("Xoá camera", systemImage: "trash", role: .destructive) { removing = true }
                }
            }
        }
        .sheet(item: $moment) {
            EventDetail(api: api, events: events, event: $0, changed: { event in
                if let i = events.firstIndex(where: { $0.id == event.id }) { events[i] = event }
            }) { _ in }
        }
        .sheet(item: $taken, onDismiss: Taken.clear) { ShareSheet(file: $0.id).ignoresSafeArea().presentationDetents([.medium, .large]) }
        .sheet(isPresented: $rewinding) { RewindView(api: api, camera: camera, found: found) { (found, playback) = ($0, true) } }
        .sheet(isPresented: $editing) { EditCameraView(api: api, camera: camera) { camera = $0; Task { await load() } } }
        .confirmationDialog("Xoá \(camera.name)? Sự kiện và vị trí trên bản đồ cũng bị xoá.", isPresented: $removing, titleVisibility: .visible) {
            Button("Xoá camera", role: .destructive) {
                Task { do { try await api.perform("DELETE", "/api/cameras/\(camera.id)"); dismiss() } catch { self.error = error } }
            }
        }
        .sheet(item: $reminder, onDismiss: { Task { await loadRain() } }) { WatchForm(api: api, cameras: cameras, watch: $0) }
        .modifier(Sorts(api: api, asked: $sorting) {
            await loadOthers()
            if let fresh = cameras.first(where: { $0.id == camera.id }) { camera = fresh }
            await loadWeather()
        })
        .task(id: camera.id) { await load() }
        .task { // somebody else may cover it, or it opens by itself
            while (try? await Task.sleep(for: .seconds(5))) != nil {
                guard let fresh: [Camera] = try? await api.get("/api/cameras") else { continue }
                for one in fresh { covered(one.id, one.private) }
            }
        }
        .task(id: camera.id) { // the server takes a new picture every five minutes
            let id = camera.id
            while (try? await Task.sleep(for: .seconds(300))) != nil {
                if let hours: Sun = try? await api.get("/api/cameras/\(id)/sun"), camera.id == id { sun = hours }
            }
        }
        .errorAlert($error)
    }

    @ViewBuilder
    private var live: some View {
        // On its side the phone is too low for a picture above the buttons.
        let row = height == .compact ? AnyLayout(HStackLayout(spacing: 0)) : AnyLayout(VStackLayout(spacing: 0))
        row {
            LivePlayer(api: api, camera: camera, profiles: detail?.profiles ?? [], turns: detail?.panTilt == true && session.role != .viewer, eye: session.role == .viewer ? nil : { covered(camera.id, $0) }).id(camera.id)
                .background { FloatingSource() }
                .overlay {
                    GeometryReader { picture in
                        VStack(spacing: 6) { ForEach(others) { small($0) } }
                            .frame(width: min(260, picture.size.width * (others.count > 1 ? 0.3 : 0.4))).padding(8)
                            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomLeading)
                    }
                }
            VStack(spacing: 0) { below }
        }
    }

    @ViewBuilder
    private var below: some View {
        ViewThatFits(in: .horizontal) {
            HStack { actions }
            ScrollView(.horizontal, showsIndicators: false) { HStack { actions } }
        }
        .errorAlert($floating.error)
        .padding([.horizontal, .top])
        Group {
            // Viewers change nothing, so there is nothing under Nâng cao for them to open.
            if session.role != .viewer {
                Picker("Chế độ", selection: $advanced) {
                    Text("Cơ bản").tag(false)
                    Text("Nâng cao").tag(true)
                }
                .pickerStyle(.segmented)
                .padding()
            }
            if advanced { AdvancedView(api: api, camera: camera).id(camera.id) } else { basic }
        }
    }

    /// Another camera over this one: a tap makes it the large one.
    private func small(_ other: Camera) -> some View {
        Button {
            guard let i = others.firstIndex(where: { $0.id == other.id }) else { return }
            (camera, others[i], detail, events, sun, rain) = (other, camera, nil, [], nil, nil)
        } label: {
            LivePlayer(api: api, camera: other, profiles: [], small: true).id(other.id)
                .overlay(alignment: .bottomLeading) { CameraName(name: other.name) }
                .clipShape(.rect(cornerRadius: 12))
                .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(.white, lineWidth: 2) }
                .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(other.name), hình nhỏ")
        .accessibilityHint("Chạm để đổi thành hình lớn")
        .overlay(alignment: .topTrailing) {
            Button { others.removeAll { $0.id == other.id } } label: {
                Label("Đóng hình nhỏ \(other.name)", systemImage: "xmark.circle.fill").labelStyle(.iconOnly).font(.title3).symbolRenderingMode(.palette).foregroundStyle(.white, .black.opacity(0.68))
                    .frame(width: 44, height: 44).contentShape(.rect)
            }
            .buttonStyle(.plain)
        }
    }

    @ViewBuilder
    private var actions: some View {
        Button { playback = true } label: { tool(tr("Xem lại"), "clock.arrow.circlepath") }.buttonStyle(.bordered)
        if session.role != .viewer, camera.private == nil {
            Button { rewinding = true } label: { tool("Rewind", "viewfinder") }.buttonStyle(.bordered)
        }
        if camera.private == nil {
            Button { take() } label: { tool(tr("Chụp ảnh"), "camera") }.buttonStyle(.bordered).disabled(taking)
            Tip("snapshot")
        }
        if cameras.count > 1 {
            Menu {
                ForEach(cameras.filter { $0.id != camera.id }) { other in
                    let on = others.contains { $0.id == other.id }
                    Toggle(other.name, isOn: Binding(get: { on }, set: { if $0 { others.append(other) } else { others.removeAll { $0.id == other.id } } })).disabled(!on && others.count > 1)
                }
            } label: { tool(tr("Thêm khung nhỏ"), "rectangle.inset.bottomleft.filled") }.buttonStyle(.bordered)
        }
        if Floating.isSupported {
            Button { if floating.isOn { floating.stop() } else { floating.start(api, Array(([camera] + others).prefix(Floating.most)), lock) } } label: { tool(floating.isOn ? tr("Tắt cửa sổ nổi") : tr("Cửa sổ nổi"), floating.isOn ? "pip.exit" : "pip.enter") }.buttonStyle(.bordered)
        }
        if cameras.count > 1 { Tip("several") }
    }

    private func tool(_ title: String, _ symbol: String) -> some View {
        VStack(spacing: 3) { Image(systemName: symbol); Text(title).font(.caption).lineLimit(2, reservesSpace: true).multilineTextAlignment(.center) }.frame(maxWidth: .infinity, minHeight: 44)
    }

    private var basic: some View {
        SoftList {
            if let cover = camera.private { PrivacySection(api: api, camera: camera, cover: cover) { covered(camera.id, $0) } }
            if camera.private == nil, let detail, detail.panTilt || detail.zoom, session.role != .viewer {
                Section { MovePad(api: api, camera: camera, panTilt: detail.panTilt, zoom: detail.zoom).id(camera.id) } header: { TipHeader(detail.panTilt ? "Quay quét" : "Phóng to, thu nhỏ", "pad") }
            }
            if camera.private != nil {} else if camera.offline != true, camera.events == "failed" {
                Section {
                    Label(tr("Camera không gửi được sự kiện, nên Buddy Vision không biết khi có người. ") + (session.role == .admin ? tr("Hãy kiểm tra mật khẩu và quyền ONVIF của tài khoản camera.") : tr("Hãy nhờ quản trị viên kiểm tra kết nối của camera này.")), systemImage: "bell.slash")
                    if session.role == .admin { Button("Sửa kết nối") { editing = true } }
                    HelpLink("no-events")
                }
            } else if camera.offline == true {
                Section { HelpLink("camera-lost") }
            } else if camera.events == "none" {
                Section { Label("Camera này không hỗ trợ báo sự kiện. Bạn vẫn xem trực tiếp được.", systemImage: "bell.slash").foregroundStyle(Color.muted) }
            }
            if eventsFailed { Section("Vừa xảy ra") { RetryRow(text: "Chưa tải được sự kiện") { await loadEvents() } } }
            if !events.isEmpty {
                Section {
                    ForEach(events.grouped.prefix(4), id: \.[0].id) { group in EventRow(api: api, group: group, showsCamera: false) { moment = $0 } }
                } header: { TipHeader("Vừa xảy ra", "recent") }
            }
            if weatherFailed, camera.private == nil, camera.environment != "indoor" { Section("Thời tiết hôm nay") { RetryRow(text: "Chưa tải được thời tiết") { await loadWeather() } } }
            if camera.private == nil, camera.environment != "indoor", let sun, !sun.areas.isEmpty || rain?.isEmpty == false || session.role == .admin {
                WeatherSection(api: api, camera: camera, moves: detail?.panTilt == true || detail?.zoom == true, sun: sun, rain: rain,
                               changed: { self.sun = $0 }, edit: { reminder = $0 }, sort: { sorting = .environments([camera.id: $0]) })
            }
            if alone { Section { RetryRow(text: "Chưa tải được các camera khác") { await loadOthers() } } }
            if let info = detail?.info {
                Section {
                    if session.role == .admin, !places.isEmpty {
                        PlacePicker(title: tr("Khu vực"), none: tr("Chưa xếp"), places: places, selection: Binding(get: { camera.placeId ?? 0 }, set: { sorting = .places([camera.id: $0]) }))
                    } else if let id = camera.placeId, id != 0 {
                        LabeledContent("Khu vực", value: places.path(id))
                    }
                    if let kind = camera.environment, !kind.isEmpty { LabeledContent("Loại", value: Camera.label(kind)) }
                    LabeledContent("Hãng", value: info.manufacturer)
                    LabeledContent("Mẫu", value: info.model)
                    LabeledContent("Phiên bản", value: info.firmware)
                    LabeledContent("Số máy", value: info.serial)
                } header: { TipHeader("Thông tin", "info") }
            }
        }
    }

    /// Asks the camera for a picture and opens the share sheet with it.
    private func take() {
        let camera = camera
        taking = true
        Task {
            defer { taking = false }
            do { taken = try Taken(await api.data("GET", "/api/cameras/\(camera.id)/snapshot"), of: camera.name) } catch where !error.isCancellation { self.error = error } catch {}
        }
    }

    private func covered(_ id: String, _ cover: Cover?) {
        if camera.id == id, camera.private != cover {
            camera.private = cover
            if cover == nil, detail == nil { Task { await load() } } // it was not asked while covered
        }
        if let i = others.firstIndex(where: { $0.id == id }), others[i].private != cover { others[i].private = cover }
    }

    private func load() async {
        await loadOthers()
        places = (try? await api.get("/api/places")) ?? []
        let id = camera.id
        await loadEvents()
        guard camera.id == id else { return } // swapped meanwhile
        await loadWeather()
        guard camera.id == id else { return }
        do { detail = try await api.get("/api/cameras/\(camera.id)") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func loadEvents() async {
        let id = camera.id, recent: [CameraEvent]? = try? await api.get("/api/events?camera=\(id)")
        guard camera.id == id, !Task.isCancelled else { return }
        (events, eventsFailed) = (recent ?? [], recent == nil)
    }

    private func loadOthers() async {
        do { cameras = session.layout.sorted(try await api.get("/api/cameras")); alone = false } catch { alone = !error.isCancellation }
    }

    private func loadWeather() async {
        let id = camera.id
        await loadRain()
        let hours: Sun? = try? await api.get("/api/cameras/\(id)/sun")
        guard camera.id == id, !Task.isCancelled else { return }
        (sun, weatherFailed) = (hours, hours == nil || rain == nil)
    }

    private func loadRain() async {
        guard let all: [Watch] = try? await api.get("/api/watches") else { return }
        rain = all.filter { $0.kind == "laundry" && ($0.cameraId == camera.id || $0.fromCameraId == camera.id) }
    }
}

/// A picture as a file, so what receives it sees the camera and the time in its name.
private struct Taken: Identifiable {
    let id: URL
    private static let folder = FileManager.default.temporaryDirectory.appending(path: "snapshots", directoryHint: .isDirectory)

    init(_ picture: Data, of camera: String) throws {
        Self.clear()
        try FileManager.default.createDirectory(at: Self.folder, withIntermediateDirectories: true)
        let time = Date.now.formatted(Date.ISO8601FormatStyle(dateTimeSeparator: .space, timeZone: .current).year().month().day().time(includingFractionalSeconds: false))
        id = Self.folder.appending(path: "\(camera) \(time)".components(separatedBy: CharacterSet(charactersIn: "/\\:")).joined(separator: "-") + ".jpg")
        try picture.write(to: id, options: [.atomic, .completeFileProtection])
    }

    /// Pictures of the home do not stay behind.
    static func clear() { try? FileManager.default.removeItem(at: folder) }
}

private struct ShareSheet: UIViewControllerRepresentable {
    let file: URL
    @Environment(\.dismiss) private var dismiss

    func makeUIViewController(context: Context) -> UIActivityViewController {
        let sheet = UIActivityViewController(activityItems: [file], applicationActivities: nil)
        sheet.completionWithItemsHandler = { activity, done, _, _ in if done || activity == nil { dismiss() } }
        return sheet
    }

    func updateUIViewController(_ sheet: UIActivityViewController, context: Context) {}
}

nonisolated private struct LiveRequest: Encodable { var profile: String, light: Bool }
nonisolated private struct Live: Decodable { var path: String, now: String?, lightest: Bool, wide: Bool? }

struct LivePlayer: View {
    let api: API
    var camera: Camera
    var profiles: [CameraDetail.Profile]
    var turns = false // a drag on the picture turns the camera
    var small = false // the light picture alone, over another camera
    var stays = false // in the floating window: goes on in the background and never gives up
    var eye: ((Cover?) -> Void)? // for those who may cover it
    @State private var profile = ""
    @State private var player: AVPlayer?
    @State private var fast: NowPlayer? // in place of `player`, a moment behind the camera
    @State private var quick = true // until this camera or this network needs the steadier stream
    @State private var away = false
    @State private var problem: String?
    @State private var attempt = 0
    @State private var isLive = false
    @State private var reconnecting = false
    @State private var muted = true
    @State private var full = false // the system's player, over the whole screen
    @Environment(\.scenePhase) private var phase
    @Environment(AppLock.self) private var lock
    @State private var squeezed = false // the light picture lost its shape: many cameras make 704 by 576 of a wide one
    @State private var saving = false // on "Tự động", the lighter profile is in use

    var body: some View {
        ZStack {
            Color.black
            if let cover = camera.private {
                if small { Image(systemName: "eye.slash").foregroundStyle(.white).accessibilityLabel("Đang che riêng tư") } else { CoveredPicture(cover: cover, large: true) }
            } else if still {
                Snapshot(api: api, camera: camera, refreshed: .distantPast, corners: 0, timed: !small).modifier(lens)
            } else if problem != nil, small {
                Label("Không có hình", systemImage: "video.slash").font(.caption).foregroundStyle(.white)
            } else if let problem {
                VStack(spacing: 12) {
                    Text(problem).multilineTextAlignment(.center)
                    Button("Thử lại") { attempt += 1 }.prominent()
                }
                .foregroundStyle(.white)
                .padding()
            } else if let fast {
                if small { NowVideo(player: fast) } else if !full { NowVideo(player: fast).modifier(lens) }
            } else if let player {
                if small { PlainVideo(player: player, stretched: squeezed) } else if !full { PlainVideo(player: player).modifier(lens) } // two views would fight over one player
            }
            if camera.private != nil {} else if small, !still, problem == nil, !isLive {
                ProgressView().tint(.white)
            } else if !still, problem == nil, !isLive {
                ProgressView(reconnecting ? "Đang kết nối lại" : "Đang mở camera").tint(.white).foregroundStyle(.white)
                    .padding(14).background(.black.opacity(0.68), in: .rect(cornerRadius: 16)).allowsHitTesting(false)
            }
        }
        .aspectRatio(16 / 9, contentMode: .fit)
        .overlay(alignment: .topLeading) {
            if isLive, problem == nil, !small, camera.private == nil {
                HStack(spacing: 6) { Diamond().fill(.red).frame(width: 11, height: 11); Text(saving ? "Trực tiếp, hình nhẹ" : "Trực tiếp") }
                    .font(.caption.weight(.semibold)).foregroundStyle(.white)
                    .padding(.horizontal, 10).padding(.vertical, 4).background(.black.opacity(0.68), in: .capsule).padding(8)
            }
        }
        .overlay(alignment: .bottomTrailing) {
            if !small { controls.padding(8) }
        }
        .fullScreenCover(isPresented: $full, onDismiss: { muted = player?.isMuted ?? muted; player?.play() }) {
            ZStack(alignment: .top) {
                Color.black.ignoresSafeArea()
                if let fast { NowVideo(player: fast).ignoresSafeArea() } else if let player { VideoPlayer(player: player) }
                Button("Đóng", systemImage: "xmark") { full = false }
                    .labelStyle(.iconOnly).frame(width: 44, height: 44).background(.regularMaterial, in: .circle).buttonStyle(.plain)
            }
        }
        .task(id: "\(profile)#\(attempt)#\(camera.url)#\(camera.private != nil)#\(resting)") { await play() }
        .onChange(of: phase == .active && !lock.isLocked) { _, visible in // iOS pauses it in the background, and lets go of the fast stream
            guard visible else { return }
            player?.play()
            if away, fast != nil { attempt += 1 }
            away = false
        }
        .onChange(of: phase) { if phase == .background { away = true } }
        .onDisappear { player?.pause(); (player, fast) = (nil, nil) }
    }

    /// The floating window keeps the app awake in the background, where the streams of its pages would go on unseen.
    private var resting: Bool { phase == .background && !stays && Floating.shared.isOn }

    /// The demo home shows a picture instead of a stream.
    private var still: Bool { api.demo.map { $0.clip == nil } ?? false }

    private var lens: Lens {
        Lens(turns: turns) { try await api.move(camera, pan: $0, tilt: $1) }
    }

    private var controls: some View {
        HStack(spacing: 6) {
            if camera.private == nil, player != nil || fast != nil {
                Button {
                    muted.toggle()
                    player?.isMuted = muted
                    fast?.isMuted = muted
                    if !muted, let fast, !fast.withSound { attempt += 1 } // the fast stream carries sound only for those who listen
                } label: { round(muted ? "speaker.slash.fill" : "speaker.wave.2.fill") }
                    .buttonStyle(.plain).accessibilityLabel(muted ? "Bật tiếng" : "Tắt tiếng")
                Button { full = true } label: { round("arrow.up.left.and.arrow.down.right") }
                    .buttonStyle(.plain).accessibilityLabel("Toàn màn hình")
            }
            if camera.private == nil, profiles.count > 1 {
                Menu {
                    Picker("Chất lượng", selection: $profile) {
                        Text("Tự động").tag("")
                        ForEach(profiles) { Text("\($0.name) (\($0.width) × \($0.height))").tag($0.token) }
                    }
                } label: { round("slider.horizontal.3") }
                    .accessibilityLabel("Chất lượng hình")
            }
            if let eye { Eye(api: api, camera: camera, changed: eye) }
        }
    }

    private func round(_ symbol: String) -> some View {
        Image(systemName: symbol).frame(width: 44, height: 44).background(.regularMaterial, in: .circle)
    }

    /// Plays until the view goes away. Reconnects when the picture stands still, and on "Tự động" moves to the
    /// lighter profile on mobile data or when the network cannot keep up. A quality the person picked stays.
    private func play() async {
        guard camera.private == nil, !resting else { return (player, fast, problem, isLive, full) = (nil, nil, nil, false, false) }
        guard !still else { return }
        (player, fast, problem, isLive, reconnecting, quick) = (nil, nil, nil, false, false, true)
        saving = if small { true } else if profile.isEmpty { await onMobileData() } else { false }
        var retries = 0, slow = 0.0 // seconds without a new frame, lately
        while !Task.isCancelled {
            do {
                if try await watch(&retries, &slow) { continue }
                throw URLError(.cannotConnectToHost)
            } catch where error.isCancellation {
                return
            } catch {
                (isLive, reconnecting) = (false, true)
                // Only a stream that has worked, or a server that let us in, is worth trying again.
                guard stays || retries < 5, stays || error is URLError || retries > 0 else {
                    (player, fast, problem) = (nil, nil, error is URLError ? tr("Không mở được hình trực tiếp. Hãy kiểm tra camera rồi thử lại.") : error.localizedDescription)
                    return
                }
                try? await Task.sleep(for: .seconds(1 << min(retries, 5)))
                retries += 1
            }
        }
    }

    /// Returns true to open the lighter profile, false when the stream has stopped.
    private func watch(_ retries: inout Int, _ slow: inout Double) async throws -> Bool {
        let live: Live = try await api.send("POST", "/api/cameras/\(camera.id)/live", LiveRequest(profile: profile, light: saving))
        squeezed = small && live.wide == true
        if quick, let now = live.now, let url = URL(string: now + (muted ? "" : "?sound"), relativeTo: api.base) { return try await watchNow(url, live, &retries) }
        fast = nil
        guard let url = URL(string: live.path, relativeTo: api.base) else { throw URLError(.badURL) }
        let item = AVPlayerItem(url: url.absoluteURL)
        let player = AVPlayer(playerItem: item)
        player.isMuted = muted
        self.player = player
        player.play()
        var last = 0.0, still = 0, started = false
        while item.status != .failed {
            try await Task.sleep(for: .seconds(1))
            isLive = player.timeControlStatus == .playing
            let now = player.currentTime().seconds, moved = now - last
            last = now
            if player.timeControlStatus == .paused, started { still = 0; continue }
            still = moved == 0 ? still + 1 : 0
            if still >= (started ? 5 : 25) { slow = 2; return false } // stopped for good; one that keeps stopping is a weak network
            guard started else { started = moved != 0; continue }
            slow = moved > 0.9 ? max(0, slow - 0.1) : slow + 1 - moved
            if slow == 0 { retries = 0 }
            if slow >= 5, profile.isEmpty, !saving, !live.lightest { (saving, slow) = (true, 0); return true }
        }
        return false
    }

    /// The same for the fast stream. Returns true also to open the steadier one instead.
    private func watchNow(_ url: URL, _ live: Live, _ retries: inout Int) async throws -> Bool {
        let fast = NowPlayer(isMuted: muted, steady: small), start = Date()
        if squeezed { fast.surface.video.videoGravity = .resize }
        (self.fast, player) = (fast, nil)
        var lost = false
        do {
            try await fast.play(api.demo?.clip.map(DemoHome.stream) ?? Pieces.of(url)) { isLive = true }
        } catch NowPlayer.Trouble.slow {
            isLive = false
            if profile.isEmpty, !saving, !live.lightest { saving = true } else { quick = false }
            return true
        } catch where error.isCancellation { throw error } catch { lost = true } // a format this iPhone cannot show
        try Task.checkCancellation()
        defer { isLive = false }
        if lost || !isLive && retries == 0 { quick = false; return true }
        if Date().timeIntervalSince(start) > 10 { retries = 0 }
        return false
    }

    private func onMobileData() async -> Bool {
        for await path in NWPathMonitor() { return path.isExpensive || path.isConstrained }
        return false
    }
}

/// Enlarges the picture by a pinch or a double tap. A drag then looks around, or at 1× turns the camera.
struct Lens: ViewModifier {
    var turns = false
    var move: (Double, Double) async throws -> Void = { _, _ in } // pan, tilt
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var size = CGSize(width: 1, height: 1)
    @State private var scale: CGFloat = 1
    @State private var corner = CGPoint.zero // where the picture's top left is, as a share of the frame
    @State private var pinchedFrom: CGFloat?
    @State private var draggedFrom: CGPoint?
    @State private var spent = false // the rest of a drag that became a pinch
    @State private var heading: Heading?
    @State private var mover = Mover()
    @State private var error: Error?
    // These also fall back when a gesture is cancelled, which onEnded does not tell.
    @GestureState private var pinching = false
    @GestureState private var dragging = false

    private enum Heading: String {
        case up, down, left, right

        var pan: Double { self == .left ? -0.5 : self == .right ? 0.5 : 0 }
        var tilt: Double { self == .down ? -0.5 : self == .up ? 0.5 : 0 }
        var edge: Alignment {
            switch self {
            case .up: .top
            case .down: .bottom
            case .left: .leading
            case .right: .trailing
            }
        }
    }

    private var text: String { Double(scale).formatted(.number.precision(.fractionLength(0 ... 1))) + "×" }

    func body(content: Content) -> some View {
        picture(content)
            .overlay(alignment: .bottomLeading) { chip }
            .overlay(alignment: heading?.edge ?? .center) { arrow }
            .onChange(of: pinching) { if !pinching { pinchedFrom = nil } }
            .onChange(of: dragging) { if !dragging { endDrag() } }
            .onDisappear { head(nil) }
            .errorAlert($error)
    }

    private func picture(_ content: Content) -> some View {
        content
            .scaleEffect(scale, anchor: .topLeading)
            .offset(x: corner.x * size.width, y: corner.y * size.height)
            .onGeometryChange(for: CGSize.self) { $0.size } action: { size = $0 }
            .clipped()
            .contentShape(.rect)
            .onTapGesture(count: 2) { (point: CGPoint) in
                let anchor = UnitPoint(x: point.x / size.width, y: point.y / size.height)
                withAnimation(reduceMotion ? nil : .snappy) { enlarge(to: scale > 1 ? 1 : 2, at: anchor) }
            }
            .gesture(drag, isEnabled: turns || scale > 1)
            .simultaneousGesture(pinch)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Hình camera")
            .accessibilityValue(text)
            .accessibilityAddTraits(.isImage)
            .accessibilityZoomAction { action in
                enlarge(to: action.direction == .zoomIn ? scale + 1 : scale - 1, at: action.location)
            }
    }

    @ViewBuilder
    private var chip: some View {
        if scale > 1 {
            Button { withAnimation(reduceMotion ? nil : .snappy) { enlarge(to: 1) } } label: {
                Label(text, systemImage: "plus.magnifyingglass").monospacedDigit().font(.caption.weight(.semibold)).foregroundStyle(.white)
                    .padding(.horizontal, 10).padding(.vertical, 4).background(.black.opacity(0.68), in: .capsule)
                    .frame(minWidth: 44, minHeight: 44).contentShape(.rect)
            }
            .buttonStyle(.plain).padding(.leading, 8)
            .accessibilityLabel("Phóng hình, đang \(text)").accessibilityHint("Chạm để về 1×")
        }
    }

    @ViewBuilder
    private var arrow: some View {
        if let heading {
            Image(systemName: "chevron.\(heading.rawValue)").font(.title2.bold()).foregroundStyle(.white)
                .frame(width: 44, height: 44).background(.black.opacity(0.68), in: .circle).padding(8)
                .allowsHitTesting(false).accessibilityHidden(true)
        }
    }

    private var pinch: some Gesture {
        MagnifyGesture()
            .updating($pinching) { _, state, _ in state = true }
            .onChanged { value in
                head(nil)
                let from = pinchedFrom ?? scale
                pinchedFrom = from
                enlarge(to: from * value.magnification, at: value.startAnchor)
            }
    }

    private var drag: some Gesture {
        DragGesture(minimumDistance: 12)
            .updating($dragging) { _, state, _ in state = true }
            .onChanged { value in
                if pinchedFrom != nil { spent = true }
                guard !spent, value.startLocation.x >= 30 else { return } // the edge belongs to the swipe back
                let moved = value.translation
                if scale > 1 {
                    let from = draggedFrom ?? corner
                    draggedFrom = from
                    place(CGPoint(x: from.x + moved.width / size.width, y: from.y + moved.height / size.height))
                } else if turns {
                    if abs(moved.width) > abs(moved.height) { head(moved.width > 0 ? .right : .left) } else { head(moved.height > 0 ? .down : .up) }
                }
            }
            .onEnded { _ in endDrag() }
    }

    private func endDrag() {
        (draggedFrom, spent) = (nil, false)
        head(nil)
    }

    /// `anchor` is the point that stays put.
    private func enlarge(to wanted: CGFloat, at anchor: UnitPoint = .center) {
        let next: CGFloat = wanted < 1.05 ? 1 : min(5, wanted)
        let grown = next / scale
        scale = next
        place(CGPoint(x: anchor.x - (anchor.x - corner.x) * grown, y: anchor.y - (anchor.y - corner.y) * grown))
    }

    /// Never so far that an empty edge shows.
    private func place(_ wanted: CGPoint) {
        corner = CGPoint(x: min(0, max(1 - scale, wanted.x)), y: min(0, max(1 - scale, wanted.y)))
    }

    private func head(_ to: Heading?) {
        guard to != heading else { return }
        heading = to
        mover.stop()
        guard let to else { return }
        mover.start { moving in
            try await move(moving ? to.pan : 0, moving ? to.tilt : 0)
        } onError: { error = $0 }
    }
}

/// Repeats a move until it is stopped. Commands wait for each other, or a late move could land after the stop.
@Observable private final class Mover {
    private(set) var running: Task<Void, Never>?
    @ObservationIgnored private var last: Task<Void, Never>?

    func start(_ move: @escaping (Bool) async throws -> Void, onError: @escaping (Error) -> Void) {
        guard running == nil else { return }
        let before = last
        let task = Task {
            await before?.value
            do {
                while !Task.isCancelled { // repeated within the server's 5-second limit
                    try await move(true)
                    try await Task.sleep(for: .seconds(2))
                }
            } catch where !error.isCancellation { onError(error) } catch {}
            let stopping = Task { // its own task, because this one is cancelled by now
                do { try await move(false) } catch { onError(error) }
            }
            await stopping.value
        }
        (running, last) = (task, task)
    }

    func stop() {
        running?.cancel()
        running = nil
    }
}

/// Moves while a button is held. The server also stops the camera if this phone goes silent.
struct MovePad: View {
    let api: API
    var camera: Camera
    var panTilt: Bool
    var zoom: Bool
    @State private var presets: [Choice] = []
    @State private var presetsFailed = false
    @State private var error: Error?

    var body: some View {
        VStack(spacing: 14) {
            HStack(spacing: 36) {
                if panTilt {
                    Grid(horizontalSpacing: 8, verticalSpacing: 8) {
                        GridRow { Color.clear.frame(width: 56, height: 56); hold(tr("Lên"), "chevron.up", tilt: 0.5); Color.clear.frame(width: 56, height: 56) }
                        GridRow {
                            hold(tr("Trái"), "chevron.left", pan: -0.5)
                            Image(systemName: "web.camera").foregroundStyle(Color.muted)
                            hold(tr("Phải"), "chevron.right", pan: 0.5)
                        }
                        GridRow { Color.clear.frame(width: 56, height: 56); hold(tr("Xuống"), "chevron.down", tilt: -0.5); Color.clear.frame(width: 56, height: 56) }
                    }
                }
                if zoom {
                    VStack(spacing: 8) {
                        hold(tr("Phóng to"), "plus.magnifyingglass", zoom: 0.5)
                        hold(tr("Thu nhỏ"), "minus.magnifyingglass", zoom: -0.5)
                    }
                }
            }
            Text(panTilt ? "Giữ nút, hoặc giữ và kéo trên hình về phía muốn xem." : "Giữ nút để phóng bằng ống kính.")
                .font(.subheadline).foregroundStyle(Color.muted)
            if presetsFailed { RetryRow(text: "Chưa tải được các vị trí đã lưu") { await load() } }
            if !presets.isEmpty {
                ScrollView(.horizontal) {
                    HStack {
                        ForEach(presets) { preset in
                            Button(preset.label) { send { try await api.perform("POST", "/api/cameras/\(camera.id)/presets/goto", ["token": preset.value]) } }
                                .buttonStyle(.bordered)
                        }
                    }
                }
                .scrollIndicators(.hidden)
            }
        }
        .frame(maxWidth: .infinity)
        .task { await load() }
        .errorAlert($error)
    }

    private func load() async {
        do { presets = try await api.get("/api/cameras/\(camera.id)/presets"); presetsFailed = false } catch { presetsFailed = !error.isCancellation }
    }

    private func hold(_ label: String, _ symbol: String, pan: Double = 0, tilt: Double = 0, zoom: Double = 0) -> some View {
        HoldButton(label: label, symbol: symbol) { moving in
            if moving { try await api.move(camera, pan: pan, tilt: tilt, zoom: zoom) } else { try await api.move(camera) }
        } onError: { error = $0 }
    }

    private func send(_ work: @escaping () async throws -> Void) {
        Task { do { try await work() } catch { self.error = error } }
    }
}

private struct HoldButton: View {
    var label: String
    var symbol: String
    var move: (Bool) async throws -> Void
    var onError: (Error) -> Void
    @State private var mover = Mover()

    var body: some View {
        Image(systemName: symbol)
            .font(.headline)
            .frame(width: 56, height: 56)
            .background(mover.running == nil ? AnyShapeStyle(Color(.tertiarySystemFill)) : AnyShapeStyle(.tint.opacity(0.35)), in: .rect(cornerRadius: 16))
            .contentShape(.rect)
            .gesture(DragGesture(minimumDistance: 0).onChanged { _ in start() }.onEnded { _ in mover.stop() })
            .onDisappear { mover.stop() }
            .accessibilityLabel(label)
            .accessibilityAddTraits(.isButton)
            .accessibilityAction {
                start()
                Task { try? await Task.sleep(for: .milliseconds(500)); mover.stop() }
            }
    }

    private func start() { mover.start(move, onError: onError) }
}

/// Draws whatever this camera says it can do. Nothing here knows about makers.
struct AdvancedView: View {
    let api: API
    var camera: Camera
    @State private var options: [CameraOption]?
    @State private var failed: String?
    @State private var confirming: (CameraOption, Choice)?
    @State private var signingIn = false // to a Tapo camera
    @Environment(Session.self) private var session
    @State private var saving: String? // the option on its way to the camera, or "scan"
    @State private var asked = Date() // when the camera said all this
    @State private var error: Error?

    private var asks: String {
        guard let (option, choice) = confirming else { return "" }
        return switch option.id {
        case "system/reboot": tr("Khởi động lại camera? Hình sẽ mất khoảng 1 đến 2 phút.")
        case "ptz/set-home": tr("Đặt hướng đang nhìn làm vị trí gốc? Vị trí gốc cũ bị thay.")
        default: "\(choice.label)?"
        }
    }

    private var groups: [String] {
        (options ?? []).reduce(into: []) { if !$0.contains($1.group) { $0.append($1.group) } }
    }

    var body: some View {
        SoftList {
            if options?.isEmpty == false {
                Section {
                    Text("Đọc từ camera \(when(asked)). Quét lại khi thay camera khác hoặc vừa đổi cài đặt trong app của hãng.")
                        .font(.subheadline).foregroundStyle(Color.muted)
                    rescan
                }
            }
            ForEach(groups, id: \.self) { group in
                Section(group) {
                    ForEach((options ?? []).filter { $0.group == group }) { option in
                        HStack {
                            row(option).frame(maxWidth: .infinity, alignment: .leading)
                            if saving == option.id { ProgressView().accessibilityLabel("Đang gửi tới camera") }
                        }
                    }
                }
            }
            if options?.isEmpty == false { HelpLink("advanced") }
            if session.role == .admin, options != nil {
                Section("Firmware") { NavigationLink("Xem phiên bản và nâng cấp") { FirmwareView(api: api) } }
            }
        }
        .disabled(saving != nil)
        .overlay {
            if options == nil {
                if let failed {
                    ContentUnavailableView {
                        Label("Chưa hỏi được camera", systemImage: "wifi.slash")
                    } description: { Text(failed) } actions: { Button("Thử lại") { self.failed = nil; Task { await load() } }.prominent() }
                } else { ProgressView("Đang hỏi camera có những gì") }
            }
            if options?.isEmpty == true { ContentUnavailableView { Label("Camera không có tuỳ chọn riêng", systemImage: "slider.horizontal.3") } actions: { rescan } }
        }
        .confirmationDialog(asks, isPresented: Binding(get: { confirming != nil }, set: { if !$0 { confirming = nil } }), titleVisibility: .visible) {
            if let (option, choice) = confirming { Button(choice.label, role: .destructive) { set(option, choice.value) } }
        } message: {
            if let (option, _) = confirming, option.id.hasPrefix("relay/") { Text("\(option.label). Nếu ngõ ra này nối với khoá cửa hoặc còi, nó có tác dụng ngay.") }
        }
        .sheet(isPresented: $signingIn) { NavigationStack { TapoForm(api: api, camera: camera) { await load() } } }
        .task { await load() }
        .errorAlert($error)
    }

    @ViewBuilder
    private func row(_ option: CameraOption) -> some View {
        switch option.kind {
        case "range":
            RangeRow(option: option) { set(option, $0) }
        case "choice":
            explained(option) {
                Picker(option.label, selection: Binding(get: { option.value }, set: { set(option, $0) })) {
                    ForEach(option.choices ?? []) { Text($0.label).tag($0.value) }
                }
            }
        case "toggle":
            explained(option) { Toggle(option.label, isOn: Binding(get: { option.value == "true" }, set: { set(option, $0 ? "true" : "false") })) }
        case "action":
            VStack(alignment: .leading) {
                HStack(spacing: 0) {
                    Text(option.label).font(.subheadline).foregroundStyle(Color.muted)
                    if let words = Guide.option(option.id) { Tip(option: option.label, words).padding(.vertical, -10) }
                }
                ForEach(option.choices ?? []) { choice in
                    Button(role: option.confirm ? .destructive : nil) {
                        if option.confirm { confirming = (option, choice) } else { set(option, choice.value) }
                    } label: { Text(choice.label).frame(maxWidth: .infinity, minHeight: 30) } // one width for all of a panel
                    .buttonStyle(.bordered)
                }
            }
        case "note":
            VStack(alignment: .leading, spacing: 4) {
                Label(option.label, systemImage: "info.circle.fill").font(.headline)
                Text(option.value).font(.subheadline).foregroundStyle(Color.muted)
            }
            if option.id == "vendor/imou", session.role == .admin { NavigationLink("Kết nối Imou") { SettingsPage(api: api, now: .imou) } }
            if option.id == "vendor/tapo", session.role == .admin { Button("Nhập mật khẩu TP-Link") { signingIn = true } }
        default:
            EmptyView() // a newer server may send a kind this version does not know
        }
    }

    /// The control with its name, and a "?" between them when the name is a maker's word.
    @ViewBuilder
    private func explained(_ option: CameraOption, @ViewBuilder control: () -> some View) -> some View {
        if let words = Guide.option(option.id) {
            HStack(spacing: 0) {
                Text(option.label).accessibilityHidden(true) // the control says it
                Tip(option: option.label, words).padding(.vertical, -10)
                Spacer(minLength: 8)
                control().labelsHidden()
            }
        } else { control() }
    }

    private var rescan: some View {
        Button { Task { await scan() } } label: {
            HStack {
                Label("Quét lại", systemImage: "arrow.clockwise")
                if saving == "scan" { ProgressView().accessibilityLabel("Đang hỏi camera có những gì") }
            }
        }
    }

    /// The server keeps what the camera said, so only the first visit, a change and this wait for the camera.
    private func scan() async {
        saving = "scan"
        defer { saving = nil }
        await load("?scan")
        if error == nil { AccessibilityNotification.Announcement(tr("Đã quét lại camera")).post() }
    }

    private func load(_ how: String = "") async {
        do {
            options = try await api.get("/api/cameras/\(camera.id)/options\(how)") { answer in
                asked = answer.value(forHTTPHeaderField: "Last-Modified").flatMap { try? Date($0, strategy: .http) } ?? Date()
            }
        } catch where !error.isCancellation {
            if options == nil { failed = error.localizedDescription } else { self.error = error }
        } catch {}
    }

    private func set(_ option: CameraOption, _ value: String) {
        saving = option.id
        if let i = options?.firstIndex(where: { $0.id == option.id }), option.kind != "action" { options?[i].value = value }
        Task {
            defer { saving = nil }
            var change = ["id": option.id, "value": value]
            if option.kind != "action" { change["was"] = option.value } // refused when somebody changed it meanwhile
            do { try await api.perform("PUT", "/api/cameras/\(camera.id)/options", change) } catch {
                self.error = error
                if let i = options?.firstIndex(where: { $0.id == option.id }) { options?[i].value = option.value }
            }
            if option.id != "system/reboot" { await load() } // the camera has the last word on its value
        }
    }
}

private struct TapoForm: View {
    let api: API
    var camera: Camera
    var done: () async -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var password = ""
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        SoftForm {
            Section {
                SecureField("Mật khẩu", text: $password)
                Button { save() } label: { if busy { ProgressView().frame(maxWidth: .infinity) } else { Text("Thử và lưu").frame(maxWidth: .infinity, minHeight: 30) } }
                    .prominent().disabled(busy || password.isEmpty)
            } footer: { Text("Là mật khẩu bạn đăng nhập app Tapo. Nhập một lần, các camera Tapo khác tự dùng chung.") }
        }
        .navigationTitle("Mật khẩu TP-Link").navigationBarTitleDisplayMode(.inline).tip("tapo")
        .cancels(!password.isEmpty, busy: busy)
        .errorAlert($error)
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await api.perform("PUT", "/api/cameras/\(camera.id)/tapo", ["password": password])
                await done()
                dismiss()
            } catch { self.error = error }
        }
    }
}

private struct RangeRow: View {
    var option: CameraOption
    var onSet: (String) -> Void
    @State private var value: Double

    init(option: CameraOption, onSet: @escaping (String) -> Void) {
        self.option = option
        self.onSet = onSet
        _value = State(initialValue: Double(option.value) ?? option.min)
    }

    private var text: String { value.formatted(.number.precision(.fractionLength(option.step < 1 ? 2 : 0))) }

    var body: some View {
        VStack(alignment: .leading) {
            HStack(spacing: 0) {
                Text(option.label)
                if let words = Guide.option(option.id) { Tip(option: option.label, words).padding(.vertical, -10) }
                Spacer(minLength: 8)
                Text(text).foregroundStyle(Color.muted).monospacedDigit()
            }
            Slider(value: $value, in: option.min ... option.max) { Text(option.label) } onEditingChanged: { editing in
                guard !editing else { return }
                if option.step > 0 { value = min(option.max, option.min + ((value - option.min) / option.step).rounded() * option.step) } // a "step" would draw a row of dots
                onSet(option.step < 1 ? String(format: "%.4f", value) : String(Int(value)))
            }
            .accessibilityValue(text)
        }
        .onChange(of: option.value) { value = Double(option.value) ?? value }
    }
}

struct EditCameraView: View {
    let api: API
    @State var camera: Camera
    var onSave: (Camera) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var home = 0 // another home, whose number the address carries
    @State private var password = ""
    @State private var original: Camera?
    @State private var busy = false
    @State private var error: Error?

    var body: some View {
        NavigationStack {
            SoftForm {
                TextField("Tên", text: $camera.name)
                TextField("Địa chỉ", text: $camera.url).keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                TextField("Tên đăng nhập", text: $camera.username).textInputAutocapitalization(.never).autocorrectionDisabled()
                SecureField("Mật khẩu (để trống nếu không đổi)", text: $password)
            }
            .navigationTitle("Sửa kết nối")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { SaveButton(busy: busy, action: save).disabled([camera.name, camera.url].contains { $0.trimmingCharacters(in: .whitespaces).isEmpty }) }
            }
            .cancels(original != nil && camera != original || !password.isEmpty, busy: busy)
            .onAppear {
                guard original == nil else { return }
                home = Spoke.number(camera.url)
                camera.url = Spoke.local(camera.url)
                original = camera
            }
            .errorAlert($error)
        }
    }

    private func save() {
        busy = true
        Task {
            defer { busy = false }
            do {
                let saved: Camera = try await api.send("PUT", "/api/cameras/\(camera.id)",
                                                       ["name": camera.name, "url": Spoke.address(camera.url.trimmingCharacters(in: .whitespaces), in: home), "username": camera.username, "password": password])
                onSave(saved)
                dismiss()
            } catch { self.error = error }
        }
    }
}
