import Foundation

/// Takes the server's near-real-time stream apart as it arrives: MP4 without an end, one picture or a little sound in each piece.
nonisolated struct NowFeed {
    struct Track {
        var id: UInt32
        var scale: Int32 // ticks in a second
        var codec: String // "avc1", "hvc1", "mp4a"
        var width: Int32 = 0
        var height: Int32 = 0
        var setup = Data() // the avcC or hvcC box
        var channels: UInt32 = 0
        var rate = 0.0
    }

    struct Frame {
        var track: Track
        var data: Data
        var decode: Int64
        var show: Int64
        var length: Int64
        var whole: Bool // needs no other picture
    }

    struct Broken: Error {}

    private(set) var tracks: [Track] = []
    private var rest = Data()
    private var waiting: [(from: Int, frame: Frame, size: Int)] = [] // counted from the start of the moof
    private var moof = 0 // how long the last one was

    /// Every frame that is complete now.
    mutating func add(_ data: Data) throws -> [Frame] {
        rest.append(data)
        var frames: [Frame] = []
        var at = 0
        while rest.count - at >= 8 {
            let size = Int(try rest.number(at, 4))
            guard size >= 8, size <= 32 << 20 else { throw Broken() }
            guard rest.count - at >= size else { break }
            let body = Data(rest.dropFirst(at + 8).prefix(size - 8))
            switch rest.name(at + 4) {
            case "moov": tracks = try Self.boxes(body).filter { $0.0 == "trak" }.compactMap { try Self.track($0.1) }
            case "moof": (waiting, moof) = (try pieces(body), size)
            case "mdat":
                for (from, frame, length) in waiting {
                    let start = from - moof - 8
                    guard start >= 0, start + length <= body.count else { throw Broken() }
                    var frame = frame
                    frame.data = Data(body.dropFirst(start).prefix(length))
                    frames.append(frame)
                }
                waiting = []
            default: break
            }
            at += size
        }
        rest = Data(rest.dropFirst(at))
        return frames
    }

    private static func boxes(_ data: Data) throws -> [(String, Data)] {
        var found: [(String, Data)] = [], at = 0
        while data.count - at >= 8 {
            let size = Int(try data.number(at, 4))
            guard size >= 8, size <= data.count - at else { throw Broken() }
            found.append((data.name(at + 4), Data(data.dropFirst(at + 8).prefix(size - 8))))
            at += size
        }
        return found
    }

    private static func box(_ path: String..., in data: Data) throws -> Data {
        try path.reduce(data) { data, name in
            guard let inner = try boxes(data).first(where: { $0.0 == name }) else { throw Broken() }
            return inner.1
        }
    }

    private static func track(_ trak: Data) throws -> Track? {
        let head = try box("tkhd", in: trak), clock = try box("mdia", "mdhd", in: trak)
        let list = try box("mdia", "minf", "stbl", "stsd", in: trak)
        guard let (codec, entry) = try boxes(Data(list.dropFirst(8))).first, let scale = Int32(exactly: try clock.number(clock.first == 1 ? 20 : 12, 4)), scale > 0 else { throw Broken() }
        var track = Track(id: UInt32(try head.number(head.first == 1 ? 20 : 12, 4)), scale: scale, codec: codec)
        switch codec {
        case "avc1", "hvc1":
            (track.width, track.height) = (Int32(try entry.number(24, 2)), Int32(try entry.number(26, 2)))
            track.setup = try box(codec == "avc1" ? "avcC" : "hvcC", in: Data(entry.dropFirst(78)))
        case "mp4a": (track.channels, track.rate) = (UInt32(try entry.number(16, 2)), Double(try entry.number(24, 2)))
        default: return nil
        }
        return track
    }

    private func pieces(_ moof: Data) throws -> [(from: Int, frame: Frame, size: Int)] {
        try Self.boxes(moof).filter { $0.0 == "traf" }.flatMap { _, traf -> [(from: Int, frame: Frame, size: Int)] in
            let head = try Self.box("tfhd", in: traf), clock = try Self.box("tfdt", in: traf), run = try Self.box("trun", in: traf)
            let id = UInt32(try head.number(4, 4))
            guard let track = tracks.first(where: { $0.id == id }) else { return [] }
            // What holds for every frame of the piece, unless the frame says otherwise.
            let has = try head.number(0, 4), says = try run.number(0, 4)
            var at = 8 + (has & 1 != 0 ? 8 : 0) + (has & 2 != 0 ? 4 : 0)
            func next(_ data: Data, _ there: Bool, _ at: inout Int) throws -> Int? {
                guard there else { return nil }
                defer { at += 4 }
                return Int(try data.number(at, 4))
            }
            let length = try next(head, has & 8 != 0, &at), size = try next(head, has & 0x10 != 0, &at), flags = try next(head, has & 0x20 != 0, &at)
            let count = Int(try run.number(4, 4))
            guard count <= 1000 else { throw Broken() }
            at = 8
            var from = try next(run, says & 1 != 0, &at) ?? self.moof
            let first = try next(run, says & 4 != 0, &at)
            guard var time = Int64(exactly: try clock.number(4, clock.first == 1 ? 8 : 4)) else { throw Broken() }
            return try (0 ..< count).map { i -> (from: Int, frame: Frame, size: Int) in
                let length = try next(run, says & 0x100 != 0, &at) ?? length ?? 0
                let size = try next(run, says & 0x200 != 0, &at) ?? size ?? 0
                let own = try next(run, says & 0x400 != 0, &at)
                let later = Int64(Int32(truncatingIfNeeded: try next(run, says & 0x800 != 0, &at) ?? 0))
                let marks = (i == 0 ? first ?? own : own) ?? flags ?? 0
                defer { time &+= Int64(length); from += size }
                return (from, Frame(track: track, data: Data(), decode: time, show: time &+ later, length: Int64(length), whole: marks & 0x10000 == 0), size)
            }
        }
    }
}

nonisolated private extension Data {
    /// A big-endian number. These pieces all start at index 0.
    func number(_ at: Int, _ bytes: Int) throws -> UInt64 {
        guard at >= 0, at + bytes <= count else { throw NowFeed.Broken() }
        return self[startIndex + at ..< startIndex + at + bytes].reduce(0) { $0 << 8 | UInt64($1) }
    }

    func name(_ at: Int) -> String { String(decoding: self[startIndex + at ..< startIndex + at + 4], as: UTF8.self) }
}
