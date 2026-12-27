import AVFoundation
import SwiftUI

/// Video without the system's controls, which would take the pinch and the drag for themselves.
struct PlainVideo: UIViewRepresentable {
    var player: AVPlayer
    var stretched = false

    final class Surface: UIView {
        override static var layerClass: AnyClass { AVPlayerLayer.self }
    }

    func makeUIView(context: Context) -> Surface { Surface() }
    func updateUIView(_ view: Surface, context: Context) {
        guard let layer = view.layer as? AVPlayerLayer else { return }
        (layer.player, layer.videoGravity) = (player, stretched ? .resize : .resizeAspect)
    }
}

/// A recording to open over the current screen; without a moment it opens at the newest one.
struct Replaying: Identifiable {
    var camera: Camera
    var from: Int?
    var id: String { "\(camera.id)#\(from ?? 0)" }
}

extension View {
    func replays(_ item: Binding<Replaying?>, api: API, live: @escaping (Camera) -> Void) -> some View {
        fullScreenCover(item: item) { wanted in
            NavigationStack {
                PlaybackView(api: api, camera: wanted.camera, from: wanted.from) { item.wrappedValue = nil; live(wanted.camera) }
                    .background(Color.page)
                    .navigationTitle(wanted.camera.name).navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarLeading) { Tip("replay") }
                        ToolbarItem(placement: .topBarTrailing) { Button("Đóng") { item.wrappedValue = nil } }
                    }
            }
        }
    }
}

/// Plays what the camera kept on its memory card or recorder, one day at a time.
struct PlaybackView: View {
    let api: API
    var camera: Camera
    var results: (() -> Void)? // back to what Rewind found
    var close: () -> Void

    @State private var wanted: Int? // a moment to open at, instead of the usual one
    @State private var day: Date
    @State private var recordings: [Recording]?
    @State private var hidden: [Recordings.Hidden] = [] // when it was covered
    @State private var skipped: String? // why the playing starts later than asked
    @State private var needsImou = false // its recordings come through Imou's own service
    @State private var searching = false
    @State private var noneBefore = false
    @State private var events: [CameraEvent] = []
    @State private var missing: String? // why there is nothing to choose from
    @State private var start: UUID? // changes with every jump
    @State private var position = 0.0 // unix seconds
    @State private var dragged: Double?
    @State private var player: AVPlayer?
    @State private var fast: NowPlayer? // in place of `player`, starts within seconds
    @State private var quick = true // until this iPhone turns out not to play it
    @State private var away = false
    @State private var paused = false
    @Environment(Session.self) private var session
    @Environment(\.scenePhase) private var phase
    @Environment(\.verticalSizeClass) private var height
    @Environment(AppLock.self) private var lock
    @State private var muted = true
    @State private var opening = false
    @State private var finished = false
    @State private var unmarked = false // where something happened could not be asked
    @State private var problem: String?

    init(api: API, camera: Camera, from: Int? = nil, results: (() -> Void)? = nil, close: @escaping () -> Void) {
        (self.api, self.camera, self.results, self.close) = (api, camera, results, close)
        _wanted = State(initialValue: from)
        _day = State(initialValue: Calendar.current.startOfDay(for: from.map { Date(timeIntervalSince1970: TimeInterval($0)) } ?? Date()))
    }

    private var dayEnd: Date { Calendar.current.date(byAdding: .day, value: 1, to: day) ?? day.addingTimeInterval(86400) }
    private var shown: Double { dragged ?? position }
    /// Where something happened, by the camera's own account or by what this app was told.
    private var moments: [Int] { ((recordings ?? []).filter(\.event).map(\.start) + events.map(\.at)).sorted() }

    var body: some View {
        let row = height == .compact ? AnyLayout(HStackLayout(spacing: 0)) : AnyLayout(VStackLayout(spacing: 0))
        row {
            picture
            ScrollView {
                VStack(spacing: 20) {
                    if let results {
                        Button(action: results) { Label("Về kết quả Rewind", systemImage: "viewfinder").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
                    }
                    dayPicker
                    if let missing {
                        ContentUnavailableView {
                            Label("Chưa xem lại được", systemImage: "externaldrive.badge.questionmark")
                        } description: { Text(missing) } actions: {
                            if !needsImou {
                                Button("Thử lại") { Task { await load() } }.buttonStyle(.bordered)
                                HelpLink("no-recordings")
                            } else if session.role == .admin { NavigationLink("Kết nối Imou") { SettingsPage(api: api, now: .imou) }.buttonStyle(.bordered) }
                        }
                    } else if let recordings {
                        if recordings.isEmpty {
                            ContentUnavailableView {
                                Label("Ngày này không có bản ghi", systemImage: "film")
                            } description: { Text(!hidden.isEmpty ? "Không có bản ghi nào xem được trong ngày này, vì camera có lúc đã che riêng tư. Hãy chọn ngày khác." : noneBefore ? "Không có bản ghi nào trong 30 ngày trước đó." : "Hãy chọn ngày khác. Thẻ nhớ và đầu ghi thường tự xoá bản ghi cũ khi đầy.") } actions: {
                                if searching { ProgressView() } else if !noneBefore { Button("Tìm ngày gần nhất có bản ghi") { Task { await nearest() } }.buttonStyle(.bordered) }
                                HelpLink("no-recordings")
                            }
                        } else {
                            Timeline(from: day.timeIntervalSince1970, until: dayEnd.timeIntervalSince1970, recordings: recordings, hidden: hidden, moments: moments,
                                     position: shown, drag: { dragged = $0 }, seek: { seek(Int($0)) })
                            // One hour around the moment that plays, for a finger to aim within seconds. It follows the playing, not the finger.
                            let near = min(max(position - 1800, day.timeIntervalSince1970), dayEnd.timeIntervalSince1970 - 3600)
                            Timeline(from: near, until: near + 3600, recordings: recordings, hidden: hidden, moments: moments, position: shown, close: true, drag: { dragged = $0 }, seek: { seek(Int($0)) })
                            if let skipped { Text(skipped).font(.subheadline).foregroundStyle(Color.muted) }
                            controls
                            legend
                            if unmarked { RetryRow(text: "Chưa tải được các mốc sự kiện") { await mark() } }
                        }
                    } else {
                        ProgressView("Đang hỏi camera có những bản ghi nào").frame(minHeight: 160)
                    }
                    Button(action: close) { Label("Về trực tiếp", systemImage: "dot.radiowaves.left.and.right").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
                }
                .padding()
            }
        }
        .task(id: day) { await load() }
        .task(id: start) { await play() }
        .onDisappear { player?.pause(); (player, fast) = (nil, nil) }
        .onChange(of: phase == .active && !lock.isLocked) { _, visible in // as in live video
            guard visible else { return }
            if !paused { player?.play() }
            if away, fast != nil || problem != nil { (problem, start) = (nil, UUID()) }
            away = false
        }
        .onChange(of: phase) { if phase == .background { away = true } }
    }

    private var picture: some View {
        ZStack {
            Color.black
            if api.demo != nil, fast == nil, start != nil {
                Snapshot(api: api, camera: camera, refreshed: .distantPast, corners: 0).modifier(Lens())
            } else if let player {
                PlainVideo(player: player).modifier(Lens())
            } else if let fast {
                NowVideo(player: fast).modifier(Lens())
            }
            if let problem {
                VStack(spacing: 12) {
                    Text(problem).multilineTextAlignment(.center)
                    Button("Thử lại") { seek(Int(position)) }.prominent()
                }
                .foregroundStyle(.white).padding().background(.black.opacity(0.68), in: .rect(cornerRadius: 16))
            } else if opening {
                ProgressView("Đang mở bản ghi").tint(.white).foregroundStyle(.white)
                    .padding(14).background(.black.opacity(0.68), in: .rect(cornerRadius: 16))
            }
        }
        .aspectRatio(16 / 9, contentMode: .fit)
        .overlay(alignment: .topLeading) {
            if start != nil {
                Text("Xem lại, \(clock(position))").monospacedDigit().font(.footnote.weight(.semibold)).foregroundStyle(.white)
                    .padding(.horizontal, 10).padding(.vertical, 4).background(.black.opacity(0.68), in: .capsule).padding(8)
            }
        }
        .overlay(alignment: .bottomTrailing) {
            if player != nil || fast != nil {
                Button { muted.toggle(); player?.isMuted = muted; fast?.isMuted = muted } label: {
                    Image(systemName: muted ? "speaker.slash.fill" : "speaker.wave.2.fill").frame(width: 44, height: 44).background(.regularMaterial, in: .circle)
                }
                .buttonStyle(.plain).padding(8).accessibilityLabel(muted ? "Bật tiếng" : "Tắt tiếng")
            }
        }
    }

    private var dayPicker: some View {
        HStack {
            Button("Ngày trước", systemImage: "chevron.left") { move(-1) }.labelStyle(.iconOnly).frame(minWidth: 44, minHeight: 44)
            Spacer()
            DatePicker("Ngày xem lại", selection: Binding(get: { day }, set: { day = Calendar.current.startOfDay(for: $0) }), in: ...Date(), displayedComponents: .date).labelsHidden()
            Spacer()
            Button("Ngày sau", systemImage: "chevron.right") { move(1) }.labelStyle(.iconOnly).frame(minWidth: 44, minHeight: 44).disabled(Calendar.current.isDateInToday(day))
        }
        .buttonStyle(.bordered)
    }

    private var controls: some View {
        HStack(spacing: 10) {
            let now = Int(position)
            control(tr("Sự kiện trước"), "backward.end.fill", to: moments.last { $0 < now - 10 })
            control(tr("Lùi 30 giây"), "gobackward.30", to: now - 30)
            Button {
                if finished { seek(recordings?.first?.start ?? now) } else {
                    paused.toggle()
                    if paused { player?.pause() } else { player?.play() }
                    fast?.isPaused = paused
                }
            } label: { Image(systemName: paused || finished ? "play.fill" : "pause.fill").font(.title2).frame(width: 44, height: 40) }
                .prominent().accessibilityLabel(paused || finished ? "Phát" : "Tạm dừng")
            control(tr("Tới 30 giây"), "goforward.30", to: now + 30)
            control(tr("Sự kiện sau"), "forward.end.fill", to: moments.first { $0 > now + 10 })
        }
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge) // five buttons in one row
    }

    private func control(_ label: String, _ symbol: String, to time: Int?) -> some View {
        Button { if let time { seek(time) } } label: { Image(systemName: symbol).font(.title3).frame(minWidth: 30, minHeight: 40) }
            .buttonStyle(.bordered).tint(.primary).disabled(time == nil).accessibilityLabel(label)
    }

    private var legend: some View {
        HStack(spacing: 18) {
            HStack(spacing: 6) { Diamond().fill(.tint).frame(width: 14, height: 14); Text("Có bản ghi") }
            HStack(spacing: 6) { Diamond().fill(Color.alert).frame(width: 14, height: 14); Text("Có sự kiện") }
            if !hidden.isEmpty { HStack(spacing: 6) { Image(systemName: "eye.slash"); Text("Đã che riêng tư") } }
        }
        .font(.footnote).foregroundStyle(Color.muted)
        .accessibilityHidden(true)
    }

    private func clock(_ time: Double) -> String { Date(timeIntervalSince1970: time).formatted(.dateTime.hour().minute().second()) }
    private func move(_ days: Int) { day = Calendar.current.date(byAdding: .day, value: days, to: day) ?? day }

    private func seek(_ time: Int) {
        let asked = time
        guard let time = recordings?.nearest(time) else { return }
        skipped = time > asked && hidden.contains { $0.start <= asked && asked < $0.end } ? tr("Lúc đó camera đã che riêng tư. Phát từ \(clock(Double(time))).") : nil
        (dragged, position, paused, finished, problem) = (nil, Double(time), false, false, nil)
        start = UUID()
    }

    /// Goes back to the last day before this one that has something to play.
    private func nearest() async {
        (searching, noneBefore) = (true, false)
        defer { searching = false }
        let empty = day
        do {
            for back in 1 ... 30 {
                guard let date = Calendar.current.date(byAdding: .day, value: -back, to: empty), let end = Calendar.current.date(byAdding: .day, value: 1, to: date) else { return }
                let found: Recordings = try await api.get("/api/cameras/\(camera.id)/recordings?from=\(Int(date.timeIntervalSince1970))&until=\(Int(end.timeIntervalSince1970))")
                guard day == empty else { return } // another day was picked meanwhile
                if !found.recordings.isEmpty { day = date; return }
            }
            noneBefore = true
        } catch where !error.isCancellation { missing = error.localizedDescription } catch {}
    }

    private func mark() async {
        let from = Int(day.timeIntervalSince1970), until = Int(min(dayEnd, Date()).timeIntervalSince1970)
        // shortcut: only the day's newest 50 events are marked, page through them if busy days need it
        let seen: [CameraEvent]? = try? await api.get("/api/events?camera=\(camera.id)&until=\(until)")
        guard !Task.isCancelled else { return }
        (events, unmarked) = ((seen ?? []).filter { $0.at >= from }, seen == nil)
    }

    private func load() async {
        noneBefore = false
        (hidden, skipped) = ([], nil)
        (recordings, missing, start, events, problem, finished) = (nil, nil, nil, [], nil, false)
        let from = Int(day.timeIntervalSince1970), until = Int(min(dayEnd, Date()).timeIntervalSince1970)
        do {
            let found: Recordings = try await api.get("/api/cameras/\(camera.id)/recordings?from=\(from)&until=\(until)")
            await mark()
            guard !Task.isCancelled else { return }
            (recordings, hidden) = (found.recordings, found.private ?? [])
            // Today opens a few minutes back, another day at its beginning.
            if let time = wanted {
                wanted = nil
                seek(time)
            } else if let last = found.recordings.last, let first = found.recordings.first {
                seek(Calendar.current.isDateInToday(day) ? max(last.start, last.end - 300) : first.start)
            }
        } catch where !error.isCancellation { (missing, needsImou) = (error.localizedDescription, (error as? APIError)?.code == "imou_needed") } catch {}
    }

    /// Plays from `start` until another moment is chosen, opening the recording again when it stops.
    private func play() async {
        player?.pause()
        (player, fast) = (nil, nil)
        guard start != nil else { opening = false; return }
        var tries = 0
        while !Task.isCancelled, !finished {
            let before = position
            do { try await watch() } catch where error.isCancellation { return } catch {
                if !(error is URLError) { tries = 2 } // the server said why
                if tries >= 2 {
                    (player, fast, opening) = (nil, nil, false)
                    problem = error is URLError ? tr("Bản ghi bị ngắt. Hãy thử lại.") : error.localizedDescription
                    return
                }
                try? await Task.sleep(for: .seconds(1))
            }
            tries = position > before + 2 ? 0 : tries + 1
        }
        opening = false
    }

    /// Returns after a long pause or at the end, and throws when the video stops by itself.
    private func watch() async throws {
        let end = Double(recordings?.last?.end ?? 0)
        if let demo = api.demo {
            if let clip = demo.clip { return try await watchNow(DemoHome.stream(clip), Pieces.Beginning(), Int(position)) }
            while position < end {
                try await Task.sleep(for: .seconds(1))
                if !paused { position += 1 }
            }
            finished = true
            return
        }
        opening = true
        let reply: Playback = try await api.send("POST", "/api/cameras/\(camera.id)/playback", ["at": Int(position)])
        if quick, let now = reply.now, let url = URL(string: now + "?sound", relativeTo: api.base) {
            let begins = Pieces.Beginning()
            return try await watchNow(Pieces.of(url.absoluteURL, begins), begins, reply.at)
        }
        fast = nil
        guard let url = URL(string: reply.path, relativeTo: api.base) else { throw URLError(.badURL) }
        let item = AVPlayerItem(url: url.absoluteURL)
        let player = AVPlayer(playerItem: item)
        player.isMuted = muted
        position = Double(reply.at) // the camera may begin at another picture than asked
        self.player = player
        if !paused { player.play() }
        var still = 0, rested = 0, started = false
        while item.status != .failed {
            try await Task.sleep(for: .seconds(1))
            if paused { rested += 1; continue }
            if rested > 15 { return } // the server has let go of it meanwhile
            rested = 0
            let now = item.currentDate()?.timeIntervalSince1970 ?? Double(reply.at) // the player's own time counts made-up pieces in front too
            if now > position { (still, position) = (0, now) } else { still += 1 }
            if player.timeControlStatus == .playing, player.currentTime().seconds > 0 { (started, opening) = (true, false) }
            if position >= end - 2 { finished = true; return }
            if still >= 8, started { return goOn() }
            if still >= 25 { throw URLError(.timedOut) }
        }
        throw URLError(.cannotConnectToHost)
    }

    /// The same frame by frame, which needs no whole file piece before it starts.
    private func watchNow(_ stream: AsyncThrowingStream<Data, Error>, _ begins: Pieces.Beginning, _ at: Int) async throws {
        let fast = NowPlayer(isMuted: muted, withSound: true), mine = start
        fast.isPaused = paused
        (self.fast, player, position) = (fast, nil, Double(at))
        let clock = Task {
            while !Task.isCancelled, start == mine {
                if let played = fast.played { (position, opening) = (Double(at) + played, false) }
                try await Task.sleep(for: .milliseconds(500))
            }
        }
        defer { clock.cancel() }
        do { try await fast.play(stream, from: begins) } catch NowPlayer.Trouble.paused {
            while paused { try await Task.sleep(for: .milliseconds(500)) }
            return // opens again where it was
        } catch where !error.isCancellation { quick = false; return } // a format this iPhone cannot show
        try Task.checkCancellation()
        guard let played = fast.played else { quick = false; return }
        position = Double(at) + played
        goOn()
    }

    /// The device stops at the end of each file.
    private func goOn() {
        if let next = recordings?.after(Int(position)) { position = Double(next) } else { finished = true }
    }
}

/// One day as a bar: what was recorded, when something happened, and the moment that plays.
private struct Timeline: View {
    var from: Double
    var until: Double
    var recordings: [Recording]
    var hidden: [Recordings.Hidden]
    var moments: [Int]
    var position: Double
    var close = false // an hour instead of a day
    var drag: (Double) -> Void
    var seek: (Double) -> Void

    private func time(_ at: Double) -> String { Date(timeIntervalSince1970: at).formatted(date: .omitted, time: .shortened) }

    var body: some View {
        VStack(spacing: 4) {
            if close { Text("Một giờ quanh lúc này").font(.footnote).foregroundStyle(Color.muted) } else { Text(time(position)).font(.title3.bold()).monospacedDigit() }
            GeometryReader { frame in
                let width = frame.size.width
                let x = { (at: Double) in width * CGFloat((min(max(at, from), until) - from) / (until - from)) }
                ZStack(alignment: .topLeading) {
                    Rectangle().fill(Color(.tertiarySystemFill))
                    Canvas { canvas, size in
                        for part in recordings where Double(part.end) > from && Double(part.start) < until {
                            let left = x(Double(part.start))
                            canvas.fill(Path(CGRect(x: left, y: 0, width: max(1.5, x(Double(part.end)) - left), height: size.height)), with: .style(TintShapeStyle().opacity(0.55)))
                        }
                        for part in hidden where Double(part.end) > from && Double(part.start) < until { // hatched
                            let left = x(Double(part.start)), right = max(left + 3, x(Double(part.end)))
                            var lines = Path()
                            for at in stride(from: left - size.height, to: right, by: 7) { lines.move(to: CGPoint(x: at, y: size.height)); lines.addLine(to: CGPoint(x: at + size.height, y: 0)) }
                            canvas.drawLayer { layer in
                                layer.clip(to: Path(CGRect(x: left, y: 0, width: right - left, height: size.height)))
                                layer.stroke(lines, with: .color(.muted), lineWidth: 1.5)
                            }
                        }
                        for moment in moments where Double(moment) >= from && Double(moment) <= until {
                            canvas.fill(Path(CGRect(x: x(Double(moment)) - 1, y: 0, width: 3, height: size.height)), with: .color(.alert))
                        }
                    }
                    Capsule().fill(Color.primary).frame(width: 4).offset(x: x(position) - 2)
                }
                .clipShape(.rect(cornerRadius: 12))
                .contentShape(.rect)
                .gesture(DragGesture(minimumDistance: 0)
                    .onChanged { drag(from + (until - from) * Double(min(max($0.location.x / width, 0), 1))) }
                    .onEnded { seek(from + (until - from) * Double(min(max($0.location.x / width, 0), 1))) })
            }
            .frame(height: close ? 44 : 64)
            HStack {
                ForEach(0 ..< 5) { mark in
                    Text(close ? time(from + Double(mark) * 900) : "\(mark * 6)h").monospacedDigit()
                    if mark < 4 { Spacer() }
                }
            }
            .font(.footnote).foregroundStyle(Color.muted).accessibilityHidden(true)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(close ? "Một giờ quanh lúc này" : "Dòng thời gian")
        .accessibilityValue(time(position) + (hidden.contains { Double($0.start) <= position && position < Double($0.end) } ? ", " + tr("đã che riêng tư") : ""))
        .accessibilityHint(close ? "Vuốt lên hoặc xuống để đi tới hoặc lùi 10 giây" : "Vuốt lên hoặc xuống để đi tới hoặc lùi 10 phút")
        .accessibilityAdjustableAction { seek(position + ($0 == .increment ? 1 : -1) * (close ? 10 : 600)) }
    }
}
