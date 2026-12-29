import AVFoundation
import SwiftUI

/// Shows the near-real-time stream as close to the camera as the network allows, and says so when the network does not.
/// A recording plays from its first picture to its last instead. The same rules as the web's live.js.
@Observable final class NowPlayer {
    enum Trouble: Error { case slow, format, paused }

    final class Surface: UIView {
        override static var layerClass: AnyClass { AVSampleBufferDisplayLayer.self }
        var video: AVSampleBufferDisplayLayer { layer as! AVSampleBufferDisplayLayer }
    }

    static let close = 0.12, evenly = 0.5, far = 1.0 // seconds kept in hand: at best, for small pictures, and on an uneven network

    let surface = Surface()
    let withSound: Bool
    let steady: Bool // small pictures, often many at once: light profiles send few frames a second, so they stay a little further behind
    var isMuted: Bool { didSet { sound.isMuted = isMuted } }
    @ObservationIgnored private let sound = AVSampleBufferAudioRenderer()
    @ObservationIgnored private let clock = AVSampleBufferRenderSynchronizer()
    @ObservationIgnored private var feed = NowFeed()
    @ObservationIgnored private var formats: [UInt32: CMFormatDescription] = [:]
    @ObservationIgnored private var newest: [String: Double] = [:] // the end of what each track has
    @ObservationIgnored private var begun = 0.0 // by the iPhone's own clock, as the next four
    @ObservationIgnored private var calm = 0.0
    @ObservationIgnored private var looked = 0.0
    @ObservationIgnored private var base = Double.infinity
    @ObservationIgnored private var hand: Double
    @ObservationIgnored private var late = 0
    @ObservationIgnored private var begins: Pieces.Beginning? // of a recording
    @ObservationIgnored private var first: Double? // picture of it
    @ObservationIgnored private var filling = true // too little in hand to go on
    @ObservationIgnored var isPaused = false { didSet { if begun > 0 { run() } } } // only for a recording

    /// How far into the recording it is, in seconds. Nil before the first picture.
    var played: Double? {
        guard let begins, begun > 0 else { return nil }
        return max(0, min(clock.currentTime().seconds, last) - begins.at.withLock { $0 })
    }
    private var last: Double { newest["avc1"] ?? newest["hvc1"] ?? 0 }

    init(isMuted: Bool, withSound: Bool? = nil, steady: Bool = false) {
        (self.isMuted, self.withSound, self.steady, hand) = (isMuted, withSound ?? !isMuted, steady, steady ? Self.evenly : Self.close)
        sound.isMuted = isMuted
        clock.addRenderer(surface.video.sampleBufferRenderer)
        clock.delaysRateChangeUntilHasSufficientMediaData = false
        surface.video.videoGravity = .resizeAspect
    }

    /// Plays until the stream ends. `shown` is called once there is a picture.
    func play(_ stream: AsyncThrowingStream<Data, Error>, from begins: Pieces.Beginning? = nil, shown: () -> Void = {}) async throws {
        self.begins = begins
        defer {
            clock.rate = 0
            sound.stopRequestingMediaData()
            sound.flush()
        }
        for try await data in stream {
            let before = last
            for frame in try feed.add(data) { try take(frame) }
            let video = surface.video.sampleBufferRenderer
            guard video.status != .failed, sound.status != .failed else { throw Trouble.format }
            guard !video.requiresFlushToResumeDecoding else { return } // after a while in the background
            if begun == 0, !newest.isEmpty { shown() }
            if begins == nil { try steer() } else { try fill(before) }
        }
        guard begins != nil, begun > 0 else { return }
        filling = false
        run()
        while clock.currentTime().seconds < last { try await Task.sleep(for: .milliseconds(250)) } // what is in hand
    }

    /// A recording waits for more when it runs dry, and skips nothing.
    private func fill(_ before: Double) throws {
        guard let first else { return }
        if begun == 0 {
            begun = CACurrentMediaTime()
            clock.setRate(0, time: CMTime(seconds: first, preferredTimescale: 90000))
        } else if !filling, clock.currentTime().seconds > before {
            filling = true
            clock.setRate(0, time: CMTime(seconds: before, preferredTimescale: 90000))
        }
        let ahead = last - clock.currentTime().seconds
        if isPaused, ahead > 30 { throw Trouble.paused } // do not fill the memory
        if ahead > 0.5 { filling = false }
        run()
    }

    private func run() {
        let rate: Float = isPaused || filling ? 0 : 1
        if clock.rate != rate { clock.rate = rate }
    }

    private func take(_ frame: NowFeed.Frame) throws {
        let track = frame.track
        guard withSound || track.codec != "mp4a" else { return }
        if formats[track.id] == nil {
            formats[track.id] = try NowSamples.format(track)
            if track.codec == "mp4a" { clock.addRenderer(sound) }
        }
        guard let format = formats[track.id], !frame.data.isEmpty else { return }
        let sample = try NowSamples.sample(frame, format)
        if track.codec == "mp4a" { sound.enqueue(sample) } else { surface.video.sampleBufferRenderer.enqueue(sample) }
        if track.codec != "mp4a", first == nil { first = Double(frame.show) / Double(track.scale) }
        newest[track.codec] = max(newest[track.codec] ?? 0, Double(frame.show + frame.length) / Double(track.scale))
    }

    private func steer() throws {
        guard let last = newest.values.min() else { return }
        let now = CACurrentMediaTime(), ahead = last - clock.currentTime().seconds
        if begun == 0 {
            (begun, calm) = (now, now)
            jump(to: last - hand)
        } else if ahead < 0 { // the frames came unevenly: keep a little more in hand
            if now - begun > 1 { (hand, calm) = (min(Self.far, hand * 1.5), now) }
            jump(to: last - hand)
        } else if ahead > hand + (now - begun < 1 ? 0.15 : 1) { // at first comes all since the last whole picture
            jump(to: last - hand)
        } else {
            let rate: Float = ahead > hand * 1.5 + 0.05 ? 1.1 : ahead < hand / 3 ? (steady ? 0.5 : 0.95) : steady && ahead < hand * 0.8 ? 0.9 : 1
            if clock.rate != rate { clock.rate = rate }
        }
        guard now - looked >= 0.5 else { return }
        looked = now
        // The network's own delay grows when it cannot keep up. The two clocks drift apart a little, hence the small step.
        base = min(base + 0.0001, now - last)
        late = now - last - base > 1.5 ? late + 1 : 0
        if late > 3 { throw Trouble.slow }
        if !steady, now - calm > 20 { (hand, calm) = (max(Self.close, hand * 0.8), now) }
    }

    private func jump(to time: Double) { clock.setRate(1, time: CMTime(seconds: time, preferredTimescale: 90000)) }
}

struct NowVideo: UIViewRepresentable {
    var player: NowPlayer

    /// The surface moves between the page and the full screen, so each place gets a holder of its own.
    func makeUIView(context: Context) -> UIView { UIView() }
    func updateUIView(_ view: UIView, context: Context) {
        guard player.surface.superview !== view else { return }
        player.surface.frame = view.bounds
        player.surface.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.subviews.forEach { $0.removeFromSuperview() }
        view.addSubview(player.surface)
    }
}
