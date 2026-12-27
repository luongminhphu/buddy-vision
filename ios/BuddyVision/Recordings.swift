import Foundation

/// A stretch of video on the camera's memory card or the recorder.
nonisolated struct Recording: Codable, Equatable {
    var start: Int
    var end: Int
    var event: Bool // recorded because something happened
}

nonisolated struct Recordings: Codable {
    nonisolated struct Hidden: Codable { var start: Int; var end: Int }
    var recordings: [Recording]
    var `private`: [Hidden]? // when the camera was covered, which can't be played
}
nonisolated struct Playback: Codable { var path: String; var now: String?; var at: Int }

nonisolated extension [Recording] {
    /// The moment to play for a tap at `time`: that moment, the next recording after a gap, or the end of the last one.
    func nearest(_ time: Int) -> Int? {
        if let next = first(where: { $0.end > time }) { return Swift.max(next.start, time) }
        return last.map { Swift.max($0.start, $0.end - 10) }
    }

    /// Where to go on when the video stopped at `time`, as it does at the end of each file: a second later, so as not to get
    /// the last picture again, or in the next recording. Nil after the last one.
    func after(_ time: Int) -> Int? {
        var next = time + 1
        if let here = first(where: { $0.start <= time && time < $0.end }), time > here.end - 5 { next = here.end }
        return first { $0.end - 1 > next }.map { Swift.max($0.start, next) }
    }
}
