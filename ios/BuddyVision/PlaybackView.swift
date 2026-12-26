import AVFoundation
import SwiftUI

/// Video without the system's controls, which would take the pinch and the drag for themselves.
struct PlainVideo: UIViewRepresentable {
    var player: AVPlayer

    final class Surface: UIView {
        override static var layerClass: AnyClass { AVPlayerLayer.self }
    }

    func makeUIView(context: Context) -> Surface { Surface() }
    func updateUIView(_ view: Surface, context: Context) { (view.layer as? AVPlayerLayer)?.player = player }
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
    @State private var events: [CameraEvent] = []
    @State private var missing: String? // why there is nothing to choose from
    @State private var start: UUID? // changes with every jump
    @State private var position = 0.0 // unix seconds
    @State private var dragged: Double?
    @State private var player: AVPlayer?
    @State private var paused = false
    @Environment(\.scenePhase) private var phase
    @Environment(\.verticalSizeClass) private var height
    @Environment(AppLock.self) private var lock
    @State private var muted = true
    @State private var opening = false
    @State private var finished = false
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
                VStack(spacing: 18) {
                    if let results {
                        Button(action: results) { Label("Về kết quả Rewind", systemImage: "viewfinder").frame(maxWidth: .infinity, minHeight: 34) }.buttonStyle(.bordered)
                    }
                    dayPicker
                    if let missing {
                        ContentUnavailableView {
                            Label("Chưa xem lại được", systemImage: "externaldrive.badge.questionmark")
                        } description: { Text(missing) } actions: { Button("Thử lại") { Task { await load() } }.buttonStyle(.bordered) }
                    } else if let recordings {
                        if recordings.isEmpty {
                            ContentUnavailableView("Ngày này không có bản ghi", systemImage: "film", description: Text("Hãy chọn ngày khác. Thẻ nhớ và đầu ghi thường tự xoá bản ghi cũ khi đầy."))
                        } else {
                            Timeline(from: day.timeIntervalSince1970, until: dayEnd.timeIntervalSince1970, recordings: recordings, moments: moments,
                                     position: shown, drag: { dragged = $0 }, seek: { seek(Int($0)) })
                            controls
                            legend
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
        .onDisappear { player?.pause(); player = nil }
        .onChange(of: phase == .active && !lock.isLocked) { _, visible in if visible, !paused { player?.play() } }
    }

    private var picture: some View {
        ZStack {
            Color.black
            if api.demo != nil, start != nil {
                Snapshot(api: api, camera: camera, refreshed: .distantPast, corners: 0).modifier(Lens())
            } else if let player {
                PlainVideo(player: player).modifier(Lens())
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
            if player != nil {
                Button { muted.toggle(); player?.isMuted = muted } label: {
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
            control("Sự kiện trước", "backward.end.fill", to: moments.last { $0 < now - 10 })
            control("Lùi 30 giây", "gobackward.30", to: now - 30)
            Button {
                if finished { seek(recordings?.first?.start ?? now) } else {
                    paused.toggle()
                    if paused { player?.pause() } else { player?.play() }
                }
            } label: { Image(systemName: paused || finished ? "play.fill" : "pause.fill").font(.title2).frame(width: 44, height: 40) }
                .prominent().accessibilityLabel(paused || finished ? "Phát" : "Tạm dừng")
            control("Tới 30 giây", "goforward.30", to: now + 30)
            control("Sự kiện sau", "forward.end.fill", to: moments.first { $0 > now + 10 })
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
        }
        .font(.footnote).foregroundStyle(Color.muted)
        .accessibilityHidden(true)
    }

    private func clock(_ time: Double) -> String { Date(timeIntervalSince1970: time).formatted(.dateTime.hour().minute().second()) }
    private func move(_ days: Int) { day = Calendar.current.date(byAdding: .day, value: days, to: day) ?? day }

    private func seek(_ time: Int) {
        guard let time = recordings?.nearest(time) else { return }
        (dragged, position, paused, finished, problem) = (nil, Double(time), false, false, nil)
        start = UUID()
    }

    private func load() async {
        (recordings, missing, start, events, problem, finished) = (nil, nil, nil, [], nil, false)
        let from = Int(day.timeIntervalSince1970), until = Int(min(dayEnd, Date()).timeIntervalSince1970)
        do {
            let found: Recordings = try await api.get("/api/cameras/\(camera.id)/recordings?from=\(from)&until=\(until)")
            // shortcut: only the day's newest 50 events are marked, page through them if busy days need it
            let seen: [CameraEvent] = (try? await api.get("/api/events?camera=\(camera.id)&until=\(until)")) ?? []
            guard !Task.isCancelled else { return }
            events = seen.filter { $0.at >= from }
            recordings = found.recordings
            // Today opens a few minutes back, another day at its beginning.
            if let time = wanted {
                wanted = nil
                seek(time)
            } else if let last = found.recordings.last, let first = found.recordings.first {
                seek(Calendar.current.isDateInToday(day) ? max(last.start, last.end - 300) : first.start)
            }
        } catch where !error.isCancellation { missing = error.localizedDescription } catch {}
    }

    /// Plays from `start` until another moment is chosen, opening the recording again when it stops.
    private func play() async {
        player?.pause()
        player = nil
        guard start != nil else { opening = false; return }
        var tries = 0
        while !Task.isCancelled, !finished {
            let before = position
            do { try await watch() } catch where error.isCancellation { return } catch {
                if !(error is URLError) { tries = 2 } // the server said why
                if tries >= 2 {
                    (player, opening) = (nil, false)
                    problem = error is URLError ? "Bản ghi bị ngắt. Hãy thử lại." : error.localizedDescription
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
        if api.demo != nil {
            while position < end {
                try await Task.sleep(for: .seconds(1))
                if !paused { position += 1 }
            }
            finished = true
            return
        }
        opening = true
        let reply: Playback = try await api.send("POST", "/api/cameras/\(camera.id)/playback", ["at": Int(position)])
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
            let now = Double(reply.at) + player.currentTime().seconds
            if now > position { (still, position) = (0, now) } else { still += 1 }
            if player.timeControlStatus == .playing, player.currentTime().seconds > 0 { (started, opening) = (true, false) }
            if position >= end - 2 { finished = true; return }
            if still >= (started ? 8 : 25) { throw URLError(.timedOut) }
        }
        throw URLError(.cannotConnectToHost)
    }
}

/// One day as a bar: what was recorded, when something happened, and the moment that plays.
private struct Timeline: View {
    var from: Double
    var until: Double
    var recordings: [Recording]
    var moments: [Int]
    var position: Double
    var drag: (Double) -> Void
    var seek: (Double) -> Void

    private func time(_ at: Double) -> String { Date(timeIntervalSince1970: at).formatted(date: .omitted, time: .shortened) }

    var body: some View {
        VStack(spacing: 4) {
            Text(time(position)).font(.title3.bold()).monospacedDigit().accessibilityHidden(true)
            GeometryReader { frame in
                let width = frame.size.width
                let x = { (at: Double) in width * CGFloat((min(max(at, from), until) - from) / (until - from)) }
                ZStack(alignment: .topLeading) {
                    Rectangle().fill(Color(.tertiarySystemFill))
                    Canvas { canvas, size in
                        for part in recordings {
                            let left = x(Double(part.start))
                            canvas.fill(Path(CGRect(x: left, y: 0, width: max(1.5, x(Double(part.end)) - left), height: size.height)), with: .style(TintShapeStyle().opacity(0.55)))
                        }
                        for moment in moments {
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
            .frame(height: 64)
            HStack {
                ForEach([0, 6, 12, 18, 24], id: \.self) { hour in
                    Text("\(hour)h").monospacedDigit()
                    if hour < 24 { Spacer() }
                }
            }
            .font(.footnote).foregroundStyle(Color.muted).accessibilityHidden(true)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("Dòng thời gian")
        .accessibilityValue(time(position))
        .accessibilityHint("Vuốt lên hoặc xuống để đi tới hoặc lùi 10 phút")
        .accessibilityAdjustableAction { seek(position + ($0 == .increment ? 600 : -600)) }
    }
}
