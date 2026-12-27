// Fetches the clip the way the app does, takes it apart and decodes it. On a Mac, in ios/:
// swiftc -swift-version 6 -default-isolation MainActor -parse-as-library BuddyVision/NowFeed.swift BuddyVision/NowSamples.swift BuddyVision/Recordings.swift BuddyVisionUITests/clip.swift Tests/now.swift -o now && ./now
import AVFoundation
import VideoToolbox

@main struct Check {
    static func main() async throws {
        let kept = [Recording(start: 100, end: 200, event: false), Recording(start: 300, end: 400, event: false)]
        precondition([150, 196, 250, 396].map(kept.after) == [151, 300, 300, nil], "goes on at the wrong moment")

        let folder = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try Data(base64Encoded: clipMP4.replacingOccurrences(of: "\n", with: ""))!.write(to: folder.appending(path: "now.mp4"))
        let server = Process()
        server.executableURL = URL(filePath: "/usr/bin/python3")
        server.arguments = ["-m", "http.server", "8765", "--bind", "127.0.0.1", "--directory", folder.path()]
        try server.run()
        defer { server.terminate() }

        var feed = NowFeed(), frames: [NowFeed.Frame] = []
        for _ in 0 ..< 30 where frames.isEmpty { // a new Mac needs a while to start Python
            try await Task.sleep(for: .seconds(1))
            for try await data in Pieces.of(URL(string: "http://127.0.0.1:8765/now.mp4")!) { frames += try feed.add(data) }
        }
        let video = frames.filter { $0.track.codec == "avc1" }, sound = frames.filter { $0.track.codec == "mp4a" }
        precondition(video.count == 100 && video.filter(\.whole).count == 5 && sound.count > 70, "\(video.count) pictures, \(sound.count) sounds")

        let picture = try NowSamples.format(video[0].track)
        var session: VTDecompressionSession?
        precondition(VTDecompressionSessionCreate(allocator: nil, formatDescription: picture, decoderSpecification: nil, imageBufferAttributes: nil, outputCallback: nil, decompressionSessionOut: &session) == noErr)
        for frame in video {
            var decoded = false
            let status = VTDecompressionSessionDecodeFrame(session!, sampleBuffer: try NowSamples.sample(frame, picture), flags: [], infoFlagsOut: nil) { status, _, image, _, _ in decoded = status == noErr && image != nil }
            precondition(status == noErr && decoded, "a picture did not decode")
        }

        let packed = AVAudioFormat(cmAudioFormatDescription: try NowSamples.format(sound[0].track)), plain = AVAudioFormat(standardFormatWithSampleRate: 8000, channels: 1)!
        let converter = AVAudioConverter(from: packed, to: plain)!, out = AVAudioPCMBuffer(pcmFormat: plain, frameCapacity: 8000)!
        var next = 0
        var problem: NSError?
        converter.convert(to: out, error: &problem) { _, status in
            let packet = AVAudioCompressedBuffer(format: packed, packetCapacity: 1, maximumPacketSize: sound[next].data.count)
            sound[next].data.copyBytes(to: UnsafeMutableRawBufferPointer(start: packet.data, count: sound[next].data.count))
            (packet.packetCount, packet.byteLength) = (1, UInt32(sound[next].data.count))
            packet.packetDescriptions![0] = AudioStreamPacketDescription(mStartOffset: 0, mVariableFramesInPacket: 0, mDataByteSize: UInt32(sound[next].data.count))
            next += 1
            status.pointee = .haveData
            return packet
        }
        let loudest = (0 ..< Int(out.frameLength)).map { abs(out.floatChannelData![0][$0]) }.max() ?? 0
        precondition(problem == nil && loudest > 0.02, "no tone, \(loudest)")
        print("Now: every check passed")
    }
}
