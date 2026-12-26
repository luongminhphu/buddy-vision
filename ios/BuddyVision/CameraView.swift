import AVKit
import Network
import SwiftUI

struct CameraView: View {
    let api: API
    @State var camera: Camera
    @State var second: Camera? = nil // shown small over this one
    @Environment(Session.self) private var session
    @Environment(\.dismiss) private var dismiss
    @State private var cameras: [Camera] = []
    @State private var places: [Place] = []
    @State private var playback = false
    @State private var detail: CameraDetail?
    @State private var advanced = false
    @State private var events: [CameraEvent] = []
    @State private var moment: CameraEvent?
    @State private var editing = false
    @State private var removing = false
    @State private var error: Error?

    var body: some View {
        VStack(spacing: 0) {
            if playback {
                PlaybackView(api: api, camera: camera) { playback = false }
            } else {
                live
            }
        }
        .navigationTitle(camera.name)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if session.role == .admin {
                Menu("Quản lý camera", systemImage: "ellipsis.circle") {
                    Button("Sửa kết nối", systemImage: "pencil") { editing = true }
                    Button("Xoá camera", systemImage: "trash", role: .destructive) { removing = true }
                }
            }
        }
        .sheet(item: $moment) {
            EventDetail(api: api, events: events, event: $0, changed: { event in
                if let i = events.firstIndex(where: { $0.id == event.id }) { events[i] = event }
            }) { _ in }
        }
        .sheet(isPresented: $editing) { EditCameraView(api: api, camera: camera) { camera = $0; Task { await load() } } }
        .confirmationDialog("Xoá \(camera.name)? Sự kiện và vị trí trên bản đồ cũng bị xoá.", isPresented: $removing, titleVisibility: .visible) {
            Button("Xoá camera", role: .destructive) {
                Task { do { try await api.perform("DELETE", "/api/cameras/\(camera.id)"); dismiss() } catch { self.error = error } }
            }
        }
        .task(id: camera.id) { await load() }
        .errorAlert($error)
    }

    @ViewBuilder
    private var live: some View {
        LivePlayer(api: api, camera: camera, profiles: detail?.profiles ?? []).id(camera.id)
            .overlay(alignment: .bottomTrailing) { if let second { small(second) } }
        ViewThatFits(in: .horizontal) {
            HStack { actions }
            VStack { actions }
        }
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

    /// The second camera: a tap makes it the large one.
    private func small(_ other: Camera) -> some View {
        Button { (camera, second, detail, events) = (other, camera, nil, []) } label: {
            LivePlayer(api: api, camera: other, profiles: [], small: true).id(other.id)
                .overlay(alignment: .bottomLeading) {
                    Text(other.name).font(.footnote.weight(.semibold)).lineLimit(1).foregroundStyle(.white)
                        .padding(.horizontal, 6).padding(.vertical, 2).background(.black.opacity(0.68), in: .rect(cornerRadius: 6)).padding(4)
                }
                .clipShape(.rect(cornerRadius: 12))
                .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(.white, lineWidth: 2) }
                .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(other.name), hình nhỏ")
        .accessibilityHint("Chạm để đổi thành hình lớn")
        .containerRelativeFrame(.horizontal) { width, _ in min(260, width * 0.4) }
        .overlay(alignment: .topTrailing) {
            Button("Đóng hình nhỏ", systemImage: "xmark.circle.fill") { second = nil }
                .labelStyle(.iconOnly).font(.title3).symbolRenderingMode(.palette).foregroundStyle(.white, .black.opacity(0.68))
                .buttonStyle(.plain).frame(width: 44, height: 44).contentShape(.rect)
        }
        .padding(8)
    }

    @ViewBuilder
    private var actions: some View {
        Button { playback = true } label: { Label("Xem lại", systemImage: "clock.arrow.circlepath").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
        if cameras.count > 1 {
            Menu {
                ForEach(cameras.filter { $0.id != camera.id }) { other in Button(other.name) { second = other } }
            } label: { Label("Xem thêm camera", systemImage: "pip").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
        }
    }

    private var basic: some View {
        SoftList {
            if detail?.ptz == true, session.role != .viewer {
                Section("Quay quét") { MovePad(api: api, camera: camera).id(camera.id) }
            }
            if camera.offline != true, camera.events == "failed" {
                Section {
                    Label("Camera không gửi được sự kiện, nên Buddy Vision không biết khi có người. " + (session.role == .admin ? "Hãy kiểm tra mật khẩu và quyền ONVIF của tài khoản camera." : "Hãy nhờ quản trị viên kiểm tra kết nối của camera này."), systemImage: "bell.slash")
                    if session.role == .admin { Button("Sửa kết nối") { editing = true } }
                }
            } else if camera.events == "none" {
                Section { Label("Camera này không hỗ trợ báo sự kiện. Bạn vẫn xem trực tiếp được.", systemImage: "bell.slash").foregroundStyle(Color.muted) }
            }
            if !events.isEmpty {
                Section("Vừa xảy ra") {
                    ForEach(events.grouped.prefix(4), id: \.[0].id) { group in EventRow(api: api, group: group, showsCamera: false) { moment = $0 } }
                }
            }
            if let info = detail?.info {
                Section("Thông tin") {
                    if session.role == .admin, !places.isEmpty {
                        PlacePicker(title: "Khu vực", none: "Chưa xếp", places: places, selection: Binding(get: { camera.placeId ?? 0 }, set: { setPlace($0) }))
                    } else if let id = camera.placeId, id != 0 {
                        LabeledContent("Khu vực", value: places.path(id))
                    }
                    LabeledContent("Hãng", value: info.manufacturer)
                    LabeledContent("Mẫu", value: info.model)
                    LabeledContent("Phiên bản", value: info.firmware)
                    LabeledContent("Số máy", value: info.serial)
                }
            }
        }
    }

    private func load() async {
        cameras = session.layout.sorted((try? await api.get("/api/cameras")) ?? [])
        places = (try? await api.get("/api/places")) ?? []
        let id = camera.id, recent: [CameraEvent] = (try? await api.get("/api/events?camera=\(id)")) ?? []
        guard camera.id == id else { return } // swapped meanwhile
        events = recent
        do { detail = try await api.get("/api/cameras/\(camera.id)") } catch where !error.isCancellation { self.error = error } catch {}
    }

    private func setPlace(_ place: Int) {
        let before = camera.placeId
        camera.placeId = place
        Task {
            do { try await api.perform("PUT", "/api/cameras/\(camera.id)/place", ["placeId": place]) } catch {
                camera.placeId = before
                self.error = error
            }
        }
    }
}

nonisolated private struct LiveRequest: Encodable { var profile: String, light: Bool }
nonisolated private struct Live: Decodable { var path: String, lightest: Bool }

struct LivePlayer: View {
    let api: API
    var camera: Camera
    var profiles: [CameraDetail.Profile]
    var small = false // the light picture alone, over another camera
    @State private var profile = ""
    @State private var player: AVPlayer?
    @State private var problem: String?
    @State private var attempt = 0
    @State private var isLive = false
    @State private var reconnecting = false
    @State private var saving = false // on "Tự động", the lighter profile is in use

    var body: some View {
        ZStack {
            Color.black
            if api.demo != nil {
                Snapshot(api: api, camera: camera, refreshed: .distantPast, corners: 0)
            } else if problem != nil, small {
                Label("Không có hình", systemImage: "video.slash").font(.footnote).foregroundStyle(.white)
            } else if let problem {
                VStack(spacing: 12) {
                    Text(problem).multilineTextAlignment(.center)
                    Button("Thử lại") { attempt += 1 }.prominent()
                }
                .foregroundStyle(.white)
                .padding()
            } else if let player {
                if small { PlainVideo(player: player) } else { VideoPlayer(player: player) }
            }
            if small, api.demo == nil, problem == nil, !isLive {
                ProgressView().tint(.white)
            } else if api.demo == nil, problem == nil, !isLive {
                ProgressView(reconnecting ? "Đang kết nối lại" : "Đang mở camera").tint(.white).foregroundStyle(.white)
                    .padding(14).background(.black.opacity(0.68), in: .rect(cornerRadius: 16)).allowsHitTesting(false)
            }
        }
        .aspectRatio(16 / 9, contentMode: .fit)
        .overlay(alignment: .topLeading) {
            if isLive, problem == nil, !small {
                HStack(spacing: 6) { Diamond().fill(.red).frame(width: 11, height: 11); Text(saving ? "Trực tiếp, hình nhẹ" : "Trực tiếp") }
                    .font(.footnote.weight(.semibold)).foregroundStyle(.white)
                    .padding(.horizontal, 10).padding(.vertical, 4).background(.black.opacity(0.68), in: .capsule).padding(8)
            }
        }
        .overlay(alignment: .topTrailing) {
            if profiles.count > 1 {
                Menu {
                    Picker("Chất lượng", selection: $profile) {
                        Text("Tự động").tag("")
                        ForEach(profiles) { Text("\($0.name) (\($0.width) × \($0.height))").tag($0.token) }
                    }
                } label: {
                    Image(systemName: "slider.horizontal.3").padding(10).background(.regularMaterial, in: .circle)
                }
                .accessibilityLabel("Chất lượng hình")
                .padding(8)
            }
        }
        .task(id: "\(profile)#\(attempt)#\(camera.url)") { await play() }
        .onDisappear { player?.pause(); player = nil }
    }

    /// Plays until the view goes away. Reconnects when the picture stands still, and on "Tự động" moves to the
    /// lighter profile on mobile data or when the network cannot keep up. A quality the person picked stays.
    private func play() async {
        guard api.demo == nil else { return }
        (player, problem, isLive, reconnecting) = (nil, nil, false, false)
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
                guard retries < 5, error is URLError || retries > 0 else {
                    (player, problem) = (nil, error is URLError ? "Không mở được hình trực tiếp. Hãy kiểm tra camera rồi thử lại." : error.localizedDescription)
                    return
                }
                try? await Task.sleep(for: .seconds(1 << retries))
                retries += 1
            }
        }
    }

    /// Returns true to open the lighter profile, false when the stream has stopped.
    private func watch(_ retries: inout Int, _ slow: inout Double) async throws -> Bool {
        let live: Live = try await api.send("POST", "/api/cameras/\(camera.id)/live", LiveRequest(profile: profile, light: saving))
        guard let url = URL(string: live.path, relativeTo: api.base) else { throw URLError(.badURL) }
        let item = AVPlayerItem(url: url.absoluteURL)
        let player = AVPlayer(playerItem: item)
        player.isMuted = true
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

    private func onMobileData() async -> Bool {
        for await path in NWPathMonitor() { return path.isExpensive || path.isConstrained }
        return false
    }
}

/// Moves while a button is held. The server also stops the camera if this phone goes silent.
struct MovePad: View {
    let api: API
    var camera: Camera
    @State private var presets: [Choice] = []
    @State private var error: Error?

    var body: some View {
        VStack(spacing: 14) {
            HStack(spacing: 36) {
                Grid(horizontalSpacing: 8, verticalSpacing: 8) {
                    GridRow { Color.clear.frame(width: 56, height: 56); hold("Lên", "chevron.up", tilt: 0.5); Color.clear.frame(width: 56, height: 56) }
                    GridRow {
                        hold("Trái", "chevron.left", pan: -0.5)
                        Image(systemName: "web.camera").foregroundStyle(Color.muted)
                        hold("Phải", "chevron.right", pan: 0.5)
                    }
                    GridRow { Color.clear.frame(width: 56, height: 56); hold("Xuống", "chevron.down", tilt: -0.5); Color.clear.frame(width: 56, height: 56) }
                }
                VStack(spacing: 8) {
                    hold("Phóng to", "plus.magnifyingglass", zoom: 0.5)
                    hold("Thu nhỏ", "minus.magnifyingglass", zoom: -0.5)
                }
            }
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
        .task { presets = (try? await api.get("/api/cameras/\(camera.id)/presets")) ?? [] }
        .errorAlert($error)
    }

    private func hold(_ label: String, _ symbol: String, pan: Double = 0, tilt: Double = 0, zoom: Double = 0) -> some View {
        HoldButton(label: label, symbol: symbol) { moving in
            try await api.perform("POST", "/api/cameras/\(camera.id)/move", moving ? ["pan": pan, "tilt": tilt, "zoom": zoom] : ["pan": 0, "tilt": 0, "zoom": 0])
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
    @State private var task: Task<Void, Never>?

    var body: some View {
        Image(systemName: symbol)
            .font(.title3.weight(.semibold))
            .frame(width: 56, height: 56)
            .background(task == nil ? AnyShapeStyle(Color(.tertiarySystemFill)) : AnyShapeStyle(.tint.opacity(0.35)), in: .rect(cornerRadius: 16))
            .contentShape(.rect)
            .gesture(DragGesture(minimumDistance: 0).onChanged { _ in start() }.onEnded { _ in stop() })
            .onDisappear(perform: stop)
            .accessibilityLabel(label)
            .accessibilityAddTraits(.isButton)
            .accessibilityAction {
                start()
                Task { try? await Task.sleep(for: .milliseconds(500)); stop() }
            }
    }

    private func start() {
        guard task == nil else { return }
        task = Task {
            do {
                while !Task.isCancelled { // repeated within the server's 5-second limit
                    try await move(true)
                    try await Task.sleep(for: .seconds(2))
                }
            } catch where !error.isCancellation { onError(error) } catch {}
        }
    }

    private func stop() {
        guard let running = task else { return }
        running.cancel()
        task = nil
        Task {
            await running.value // or a late move could land after the stop
            do { try await move(false) } catch { onError(error) }
        }
    }
}

/// Draws whatever this camera says it can do. Nothing here knows about makers.
struct AdvancedView: View {
    let api: API
    var camera: Camera
    @State private var options: [CameraOption]?
    @State private var confirming: (CameraOption, Choice)?
    @State private var busy = false
    @State private var error: Error?

    private var groups: [String] {
        (options ?? []).reduce(into: []) { if !$0.contains($1.group) { $0.append($1.group) } }
    }

    var body: some View {
        SoftList {
            ForEach(groups, id: \.self) { group in
                Section(group) {
                    ForEach((options ?? []).filter { $0.group == group }) { row($0) }
                }
            }
        }
        .disabled(busy)
        .overlay {
            if options == nil { ProgressView("Đang hỏi camera có những gì") }
            if options?.isEmpty == true { ContentUnavailableView("Camera không có tuỳ chọn riêng", systemImage: "slider.horizontal.3") }
        }
        .confirmationDialog(confirming.map { "\($0.1.label)?" } ?? "", isPresented: Binding(get: { confirming != nil }, set: { if !$0 { confirming = nil } }), titleVisibility: .visible) {
            if let (option, choice) = confirming { Button(choice.label, role: .destructive) { set(option, choice.value) } }
        }
        .task { await load() }
        .errorAlert($error)
    }

    @ViewBuilder
    private func row(_ option: CameraOption) -> some View {
        switch option.kind {
        case "range":
            RangeRow(option: option) { set(option, $0) }
        case "choice":
            Picker(option.label, selection: Binding(get: { option.value }, set: { set(option, $0) })) {
                ForEach(option.choices ?? []) { Text($0.label).tag($0.value) }
            }
        case "toggle":
            Toggle(option.label, isOn: Binding(get: { option.value == "true" }, set: { set(option, $0 ? "true" : "false") }))
        case "action":
            VStack(alignment: .leading) {
                Text(option.label).font(.subheadline).foregroundStyle(Color.muted)
                ForEach(option.choices ?? []) { choice in
                    Button(choice.label, role: option.confirm ? .destructive : nil) {
                        if option.confirm { confirming = (option, choice) } else { set(option, choice.value) }
                    }
                    .buttonStyle(.bordered)
                }
            }
        case "note":
            VStack(alignment: .leading, spacing: 4) {
                Label(option.label, systemImage: "info.circle.fill").font(.headline)
                Text(option.value).font(.subheadline).foregroundStyle(Color.muted)
            }
        default:
            EmptyView() // a newer server may send a kind this version does not know
        }
    }

    private func load() async {
        do { options = try await api.get("/api/cameras/\(camera.id)/options") } catch where !error.isCancellation {
            options = options ?? []
            self.error = error
        } catch {}
    }

    private func set(_ option: CameraOption, _ value: String) {
        busy = true
        if let i = options?.firstIndex(where: { $0.id == option.id }), option.kind != "action" { options?[i].value = value }
        Task {
            defer { busy = false }
            do { try await api.perform("PUT", "/api/cameras/\(camera.id)/options", ["id": option.id, "value": value]) } catch { self.error = error }
            if option.id != "system/reboot" { await load() } // the camera has the last word on its value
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
            LabeledContent(option.label, value: text).monospacedDigit()
            Slider(value: $value, in: option.min ... option.max, step: option.step) { Text(option.label) } onEditingChanged: { editing in
                if !editing { onSet(option.step < 1 ? String(format: "%.4f", value) : String(Int(value))) }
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
    @State private var password = ""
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
                ToolbarItem(placement: .cancellationAction) { Button("Huỷ") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button("Lưu", action: save).disabled(busy) }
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
                                                       ["name": camera.name, "url": camera.url, "username": camera.username, "password": password])
                onSave(saved)
                dismiss()
            } catch { self.error = error }
        }
    }
}
