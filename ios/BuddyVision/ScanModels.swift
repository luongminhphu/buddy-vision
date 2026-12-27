import ImageIO
import RealityKit
import SwiftUI

/// The 3D scans on the map, ready to be drawn. Each is fetched once and kept on this iPhone until the person signs out.
@Observable
final class ScanModels {
    enum State { case loading, failed, ready(Model) }

    /// One scan. Photos already hold the light of the room, so nothing is lit again, and only the inside
    /// of each surface is drawn: from above, the ceiling and the nearest walls disappear.
    final class Model {
        let entity = Entity()
        fileprivate let parts: [GLB.Part]
        fileprivate var paints: [UnlitMaterial] = []
        fileprivate var cut: Float = 0
        fileprivate var wanted: Float = 0
        fileprivate var busy = false

        fileprivate init(_ parts: [GLB.Part]) { self.parts = parts }
    }

    private(set) var states: [Int: State] = [:]
    var loading: Bool { states.values.contains { if case .loading = $0 { true } else { false } } }
    var failed: Bool { states.values.contains { if case .failed = $0 { true } else { false } } }

    private static let folder = URL.cachesDirectory.appending(path: "scans")
    static func forget() { try? FileManager.default.removeItem(at: folder) }

    /// Fetches what the map needs and hides what lies above each scan's cut.
    func prepare(_ scans: [HouseMap.Scan], _ api: API?) {
        for scan in scans {
            if case .ready(let model) = states[scan.id] { cut(model, scan.cut) }
            guard states[scan.id] == nil, let api else { continue }
            states[scan.id] = .loading
            Task {
                do {
                    let file = Self.folder.appending(path: "\(api.base.host() ?? "")-\(scan.id).glb")
                    let kept = api.demo == nil ? try? Data(contentsOf: file) : nil
                    let raw = if let kept { kept } else { try await api.data("GET", "/api/scans/\(scan.id)") }
                    try await add(scan.id, raw, cut: scan.cut)
                    guard kept == nil, api.demo == nil else { return }
                    try? FileManager.default.createDirectory(at: Self.folder, withIntermediateDirectories: true)
                    try? raw.write(to: file, options: [.atomic, .completeFileProtection]) // it shows the inside of a home
                } catch { states[scan.id] = .failed }
            }
        }
    }

    func retry(_ scans: [HouseMap.Scan], _ api: API?) {
        states = states.filter { if case .failed = $0.value { false } else { true } }
        prepare(scans, api)
    }

    func add(_ id: Int, _ raw: Data, cut top: Float = 0) async throws {
        let ready = try await Task.detached { try GLB(raw).parts.map(\.drawable) }.value
        let model = Model(ready.map(\.0))
        for (part, pixels) in ready {
            var paint = UnlitMaterial(applyPostProcessToneMap: false)
            let picture = pixels.flatMap(Self.picture) ?? part.image.flatMap { UIImage(data: $0)?.cgImage }
            // Blending neighbours would mix the colours of triangles that only lie side by side in the picture.
            let texture = if let picture { try await TextureResource(image: picture, withName: nil, options: .init(semantic: .color, mipmapsMode: pixels == nil ? .allocateAndGenerateAll : .none)) } else { TextureResource?.none }
            let tint = UIColor(red: CGFloat(part.color.x.gamma), green: CGFloat(part.color.y.gamma), blue: CGFloat(part.color.z.gamma), alpha: 1)
            paint.color = .init(tint: tint, texture: texture.map { .init($0) })
            model.paints.append(paint)
        }
        (model.cut, model.wanted) = (top, top)
        try await draw(model)
        states[id] = .ready(model)
    }

    /// A scan made on this iPhone gets its real number once the server has it.
    func rename(_ old: Int, _ new: Int) { states[new] = states[old] }

    private func cut(_ model: Model, _ top: Float) {
        model.wanted = top
        guard !model.busy, model.cut != top else { return }
        model.busy = true
        Task {
            defer { model.busy = false }
            while model.cut != model.wanted { // the finger may have moved on
                model.cut = model.wanted
                try? await draw(model)
            }
        }
    }

    private func draw(_ model: Model) async throws {
        let parts = model.parts, top = model.cut
        let shown = top > 0 ? await Task.detached { parts.map { $0.below(top) } }.value : parts
        var pieces: [Entity] = []
        for (part, paint) in zip(shown, model.paints) where !part.corners.isEmpty {
            var mesh = MeshDescriptor()
            mesh.positions = .init(part.points)
            if !part.spots.isEmpty { mesh.textureCoordinates = .init(part.spots.map { SIMD2($0.x, 1 - $0.y) }) }
            mesh.primitives = .triangles(part.corners)
            pieces.append(ModelEntity(mesh: try await MeshResource(from: [mesh]), materials: [paint]))
        }
        model.entity.children.replaceAll(pieces)
    }

    private static func picture(_ pixels: Data) -> CGImage? {
        let side = Int(Double(pixels.count / 4).squareRoot())
        guard let provider = CGDataProvider(data: pixels as CFData), let space = CGColorSpace(name: CGColorSpace.sRGB) else { return nil }
        return CGImage(width: side, height: side, bitsPerComponent: 8, bitsPerPixel: 32, bytesPerRow: side * 4, space: space,
                       bitmapInfo: CGBitmapInfo(rawValue: CGImageAlphaInfo.noneSkipLast.rawValue), provider: provider, decode: nil, shouldInterpolate: false, intent: .defaultIntent)
    }

    /// Gets a file from a scan app ready: straight on its floor, with no picture wider than 2048.
    nonisolated static func pack(_ raw: Data) throws -> (file: Data, min: SIMD3<Float>, max: SIMD3<Float>) {
        try GLB(raw).straightened { data in
            guard let source = CGImageSourceCreateWithData(data as CFData, nil), let about = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
                  max(about[kCGImagePropertyPixelWidth] as? Int ?? 0, about[kCGImagePropertyPixelHeight] as? Int ?? 0) > 2048,
                  let small = CGImageSourceCreateThumbnailAtIndex(source, 0, [kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceThumbnailMaxPixelSize: 2048] as CFDictionary)
            else { return nil }
            return UIImage(cgImage: small).jpegData(compressionQuality: 0.85)
        }
    }
}

nonisolated private extension Float {
    /// From linear light to what a picture stores.
    var gamma: Float { pow(Swift.min(Swift.max(self, 0), 1), 1 / 2.2) }
}

nonisolated private extension GLB.Part {
    /// RealityKit has no colours on points, so each triangle gets one pixel of a small picture.
    var drawable: (GLB.Part, Data?) {
        guard !tints.isEmpty, image == nil else { return (self, nil) }
        let count = corners.count / 3, side = Int(Double(count).squareRoot().rounded(.up))
        var part = GLB.Part(points: corners.map { points[Int($0)] }, spots: [], tints: [], corners: (0 ..< UInt32(corners.count)).map { $0 }, color: color, image: nil)
        var pixels = Data(repeating: 255, count: side * side * 4)
        for i in 0 ..< count {
            let tint = (0 ..< 3).reduce(SIMD3<Float>()) { $0 + tints[Int(corners[i * 3 + $1])] } / 3
            for channel in 0 ..< 3 { pixels[i * 4 + channel] = UInt8(tint[channel].gamma * 255) }
            let spot = SIMD2((Float(i % side) + 0.5) / Float(side), (Float(i / side) + 0.5) / Float(side))
            part.spots += [spot, spot, spot]
        }
        return (part, pixels)
    }
}
