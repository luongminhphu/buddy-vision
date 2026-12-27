import CoreMedia
import Foundation
import Synchronization

/// The pieces of the stream as the iPhone's decoder wants them.
enum NowSamples {
    static func format(_ track: NowFeed.Track) throws -> CMFormatDescription {
        var format: CMFormatDescription?
        if track.codec == "mp4a" {
            var plain = AudioStreamBasicDescription(mSampleRate: track.rate, mFormatID: kAudioFormatMPEG4AAC, mFormatFlags: 0, mBytesPerPacket: 0, mFramesPerPacket: 1024,
                                                    mBytesPerFrame: 0, mChannelsPerFrame: track.channels, mBitsPerChannel: 0, mReserved: 0)
            CMAudioFormatDescriptionCreate(allocator: nil, asbd: &plain, layoutSize: 0, layout: nil, magicCookieSize: 0, magicCookie: nil, extensions: nil, formatDescriptionOut: &format)
        } else {
            let hevc = track.codec == "hvc1"
            let atoms = [kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms: [hevc ? "hvcC" : "avcC": track.setup]] as CFDictionary
            CMVideoFormatDescriptionCreate(allocator: nil, codecType: hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264, width: track.width, height: track.height, extensions: atoms, formatDescriptionOut: &format)
        }
        guard let format else { throw NowFeed.Broken() }
        return format
    }

    static func sample(_ frame: NowFeed.Frame, _ format: CMFormatDescription) throws -> CMSampleBuffer {
        let block = try CMBlockBuffer(length: frame.data.count)
        try frame.data.withUnsafeBytes { try block.replaceDataBytes(with: $0) }
        let scale = frame.track.scale
        let time = CMSampleTimingInfo(duration: CMTime(value: frame.length, timescale: scale), presentationTimeStamp: CMTime(value: frame.show, timescale: scale), decodeTimeStamp: CMTime(value: frame.decode, timescale: scale))
        let sample = try CMSampleBuffer(dataBuffer: block, formatDescription: format, numSamples: 1, sampleTimings: [time], sampleSizes: [frame.data.count])
        if !frame.whole, let list = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true) as? [NSMutableDictionary] {
            list.first?[kCMSampleAttachmentKey_NotSync] = true
        }
        return sample
    }
}

/// An answer that never ends, piece by piece, the moment each arrives.
nonisolated final class Pieces: NSObject, URLSessionDataDelegate {
    /// Where in the video a recording starts, in seconds. Known before the first piece.
    nonisolated final class Beginning: Sendable { let at = Mutex(0.0) }

    private let to: AsyncThrowingStream<Data, Error>.Continuation
    private let begins: Beginning?

    private init(_ to: AsyncThrowingStream<Data, Error>.Continuation, _ begins: Beginning?) { (self.to, self.begins) = (to, begins) }

    static func of(_ url: URL, _ begins: Beginning? = nil) -> AsyncThrowingStream<Data, Error> {
        AsyncThrowingStream { to in
            let session = URLSession(configuration: .ephemeral, delegate: Pieces(to, begins), delegateQueue: nil)
            session.dataTask(with: URLRequest(url: url, timeoutInterval: begins == nil ? 10 : 30)).resume() // so long without a byte is a lost camera; a recorder searches first
            to.onTermination = { _ in session.invalidateAndCancel() }
        }
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive response: URLResponse, completionHandler: @escaping (URLSession.ResponseDisposition) -> Void) {
        if let at = (response as? HTTPURLResponse)?.value(forHTTPHeaderField: "X-Begins-At").flatMap(Double.init) { begins?.at.withLock { $0 = at } }
        completionHandler((response as? HTTPURLResponse)?.statusCode == 200 ? .allow : .cancel)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) { to.yield(data) }
    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) { to.finish() } // however it ends, the next step is the same
}
