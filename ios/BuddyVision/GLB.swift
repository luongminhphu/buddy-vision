import Foundation

/// A 3D scan in the GLB format: what Polycam and similar apps export and the server keeps.
/// Files come from outside, so every place in them is checked before it is read.
nonisolated struct GLB {
    struct Broken: Error {}

    /// Triangles with one material, in metres with Y up, in place in the model.
    struct Part {
        var points: [SIMD3<Float>]
        var spots: [SIMD2<Float>] // where each point lies in the picture, from its top left; empty without one
        var tints: [SIMD3<Float>] // a linear colour for each point; empty without them
        var corners: [UInt32] // three for each triangle
        var color: SIMD4<Float> // linear, over the whole part
        var image: Data?
    }

    var parts: [Part] = []

    private var root: [String: Any] = [:]
    private var bytes = Data()

    private nonisolated struct Layout: Decodable {
        struct Accessor: Decodable { var bufferView: Int?, byteOffset: Int?, componentType: Int, normalized: Bool?, count: Int, type: String }
        struct View: Decodable { var byteOffset: Int?, byteLength: Int, byteStride: Int? }
        struct Primitive: Decodable { var attributes: [String: Int], indices: Int?, material: Int?, mode: Int? }
        struct Mesh: Decodable { var primitives: [Primitive] }
        struct Node: Decodable { var children: [Int]?, mesh: Int?, matrix: [Float]?, translation: [Float]?, rotation: [Float]?, scale: [Float]? }
        struct Scene: Decodable { var nodes: [Int]? }
        struct Index: Decodable { var index: Int }
        struct Surface: Decodable { var baseColorFactor: [Float]?, baseColorTexture: Index? }
        struct Material: Decodable { var pbrMetallicRoughness: Surface? }
        struct Texture: Decodable { var source: Int? }
        struct Image: Decodable { var bufferView: Int? }
        var extensionsRequired: [String]?
        var accessors: [Accessor]?, bufferViews: [View]?, meshes: [Mesh]?, nodes: [Node]?, scenes: [Scene]?, scene: Int?
        var materials: [Material]?, textures: [Texture]?, images: [Image]?
    }

    init(_ file: Data) throws {
        let file = Data(file) // counts from 0
        func word(_ at: Int) throws -> Int {
            guard at >= 0, at + 4 <= file.count else { throw Broken() }
            return Int(file.withUnsafeBytes { UInt32(littleEndian: $0.loadUnaligned(fromByteOffset: at, as: UInt32.self)) })
        }
        guard try word(0) == 0x4654_6C67, try word(4) == 2, try word(16) == 0x4E4F_534A else { throw Broken() }
        let text = try word(12)
        guard 20 + text <= file.count else { throw Broken() }
        let json = file.subdata(in: 20 ..< 20 + text)
        if 28 + text <= file.count {
            let size = try word(20 + text)
            guard try word(24 + text) == 0x004E_4942, 28 + text + size <= file.count else { throw Broken() }
            bytes = file.subdata(in: 28 + text ..< 28 + text + size)
        }
        guard let layout = try? JSONDecoder().decode(Layout.self, from: json), let root = try? JSONSerialization.jsonObject(with: json) as? [String: Any],
              Set(layout.extensionsRequired ?? []).isSubset(of: ["KHR_mesh_quantization", "KHR_materials_unlit"]) else { throw Broken() }
        self.root = root
        let scene = layout.scenes?.at(layout.scene ?? 0)
        var visited = 0
        func walk(_ id: Int, _ parent: Matrix, _ depth: Int) throws {
            visited += 1
            guard let node = layout.nodes?.at(id), visited < 100_000, depth < 200 else { throw Broken() } // a loop never ends
            let place = parent * Matrix(node.matrix, node.translation, node.rotation, node.scale)
            if let mesh = node.mesh {
                for primitive in layout.meshes?.at(mesh)?.primitives ?? [] where primitive.mode ?? 4 == 4 {
                    if let part = try part(primitive, layout, place) { parts.append(part) }
                }
            }
            for child in node.children ?? [] { try walk(child, place, depth + 1) }
        }
        for node in scene?.nodes ?? [] { try walk(node, Matrix(), 0) }
        guard !parts.isEmpty else { throw Broken() }
    }

    private func part(_ primitive: Layout.Primitive, _ layout: Layout, _ place: Matrix) throws -> Part? {
        guard let id = primitive.attributes["POSITION"] else { return nil }
        let raw = try numbers(id, layout), count = raw.values.count / 3
        guard raw.width == 3, count > 0 else { throw Broken() }
        let points = (0 ..< count).map { place.apply(SIMD3(raw.values[$0 * 3], raw.values[$0 * 3 + 1], raw.values[$0 * 3 + 2])) }
        guard points.allSatisfy({ $0.x.isFinite && $0.y.isFinite && $0.z.isFinite }) else { throw Broken() }
        var spots: [SIMD2<Float>] = [], tints: [SIMD3<Float>] = []
        if let id = primitive.attributes["TEXCOORD_0"] {
            let raw = try numbers(id, layout)
            guard raw.width == 2, raw.values.count == count * 2 else { throw Broken() }
            spots = (0 ..< count).map { SIMD2(raw.values[$0 * 2], raw.values[$0 * 2 + 1]) }
        }
        if let id = primitive.attributes["COLOR_0"] {
            let raw = try numbers(id, layout), width = raw.width
            guard width == 3 || width == 4, raw.values.count == count * width else { throw Broken() }
            tints = (0 ..< count).map { SIMD3(raw.values[$0 * width], raw.values[$0 * width + 1], raw.values[$0 * width + 2]) }
        }
        let order = try primitive.indices.map { try numbers($0, layout).values }
        guard order?.allSatisfy({ $0 >= 0 && $0 < Float(count) }) ?? true else { throw Broken() }
        var corners = order?.map { UInt32($0) } ?? (0 ..< UInt32(count)).map { $0 }
        corners.removeLast(corners.count % 3)
        if place.mirrors { for i in stride(from: 0, to: corners.count, by: 3) { corners.swapAt(i, i + 1) } }
        let surface = primitive.material.flatMap { layout.materials?.at($0) }?.pbrMetallicRoughness, factor = surface?.baseColorFactor ?? []
        let image = surface?.baseColorTexture.flatMap { layout.textures?.at($0.index)?.source }.flatMap { layout.images?.at($0)?.bufferView }
        return Part(points: points, spots: spots, tints: tints, corners: corners, color: factor.count == 4 ? SIMD4(factor) : .one, image: try image.map { try view($0, layout) })
    }

    private func view(_ id: Int, _ layout: Layout) throws -> Data {
        guard let view = layout.bufferViews?.at(id) else { throw Broken() }
        let from = view.byteOffset ?? 0
        guard from >= 0, view.byteLength >= 0, from <= bytes.count, view.byteLength <= bytes.count - from else { throw Broken() }
        return bytes.subdata(in: from ..< from + view.byteLength)
    }

    /// The numbers of an accessor, one after another.
    /// Indices pass through Float too, which is exact up to 16 million points: far more than a scan that fits the size limit.
    private func numbers(_ id: Int, _ layout: Layout) throws -> (values: [Float], width: Int) {
        guard let accessor = layout.accessors?.at(id), let viewId = accessor.bufferView, let width = ["SCALAR": 1, "VEC2": 2, "VEC3": 3, "VEC4": 4][accessor.type],
              let size = [5120: 1, 5121: 1, 5122: 2, 5123: 2, 5125: 4, 5126: 4][accessor.componentType] else { throw Broken() }
        let data = try view(viewId, layout), from = accessor.byteOffset ?? 0, step = layout.bufferViews?.at(viewId)?.byteStride ?? size * width
        guard accessor.count > 0, accessor.count < 1 << 24, from >= 0, from <= data.count, step >= size * width, step <= 4096,
              from + (accessor.count - 1) * step + size * width <= data.count else { throw Broken() }
        let scaled = accessor.normalized == true
        return data.withUnsafeBytes { raw in
            var out: [Float] = []
            out.reserveCapacity(accessor.count * width)
            for i in 0 ..< accessor.count {
                for j in 0 ..< width {
                    let at = from + i * step + j * size
                    let value: Float = switch accessor.componentType {
                    case 5120: scaled ? max(Float(raw.loadUnaligned(fromByteOffset: at, as: Int8.self)) / 127, -1) : Float(raw.loadUnaligned(fromByteOffset: at, as: Int8.self))
                    case 5121: Float(raw[at]) / (scaled ? 255 : 1)
                    case 5122: scaled ? max(Float(raw.loadUnaligned(fromByteOffset: at, as: Int16.self)) / 32767, -1) : Float(raw.loadUnaligned(fromByteOffset: at, as: Int16.self))
                    case 5123: Float(raw.loadUnaligned(fromByteOffset: at, as: UInt16.self)) / (scaled ? 65535 : 1)
                    case 5125: Float(raw.loadUnaligned(fromByteOffset: at, as: UInt32.self))
                    default: raw.loadUnaligned(fromByteOffset: at, as: Float.self)
                    }
                    out.append(value)
                }
            }
            return (out, width)
        }
    }

    /// The same file with its floor at height 0, its middle at 0 and most walls along the axes, and the box around it.
    /// The rules match `straighten` in server/web/scan.js. `shrink` makes a picture lighter, or returns nil to keep it.
    func straightened(shrink: (Data) -> Data?) throws -> (file: Data, min: SIMD3<Float>, max: SIMD3<Float>) {
        var cos = Float.zero, sin = Float.zero, floors: [Int: Float] = [:]
        for part in parts {
            for i in stride(from: 0, to: part.corners.count, by: 3) {
                let a = part.points[Int(part.corners[i])], b = part.points[Int(part.corners[i + 1])] - a, c = part.points[Int(part.corners[i + 2])] - a
                var n = SIMD3(b.y * c.z - b.z * c.y, b.z * c.x - b.x * c.z, b.x * c.y - b.y * c.x)
                let length = (n * n).sum().squareRoot()
                guard length > 0, abs(a.y) < 1000 else { continue }
                n /= length
                if n.y > 0.9 { floors[Int((a.y * 20).rounded()), default: 0] += length / 2 }
                if abs(n.y) < 0.2 { let turn = 4 * atan2(n.z, n.x); cos += length / 2 * Foundation.cos(turn); sin += length / 2 * Foundation.sin(turn) }
            }
        }
        var place = Matrix(turn: atan2(sin, cos) / 4)
        var (low, high) = box(place)
        // The lowest large flat area is the floor: tables lie above it and stray points below.
        let large = (floors.values.max() ?? 0) * 0.3, floor = floors.filter { $0.value >= large }.keys.min().map { Float($0) / 20 } ?? low.y
        let shift = SIMD3(-(low.x + high.x) / 2, -floor, -(low.z + high.z) / 2)
        place.values.replaceSubrange(12 ..< 15, with: [shift.x, shift.y, shift.z])
        (low, high) = (low + shift, high + shift)

        var root = root
        var nodes = root["nodes"] as? [Any] ?? [], scenes = root["scenes"] as? [[String: Any]] ?? []
        let scene = root["scene"] as? Int ?? 0
        guard scenes.indices.contains(scene) else { throw Broken() }
        nodes.append(["matrix": place.values, "children": scenes[scene]["nodes"] ?? []] as [String: Any])
        scenes[scene]["nodes"] = [nodes.count - 1]
        (root["nodes"], root["scenes"]) = (nodes, scenes)

        // The pictures get smaller, so everything behind them moves up.
        var images = root["images"] as? [[String: Any]] ?? [], views = root["bufferViews"] as? [[String: Any]] ?? [], packed = Data()
        for i in views.indices {
            let from = views[i]["byteOffset"] as? Int ?? 0, size = views[i]["byteLength"] as? Int ?? -1
            guard from >= 0, size >= 0, from <= bytes.count, size <= bytes.count - from else { throw Broken() }
            var piece = bytes.subdata(in: from ..< from + size)
            let shown = images.indices.filter { images[$0]["bufferView"] as? Int == i }
            if !shown.isEmpty, let small = shrink(piece) {
                piece = small
                for image in shown { images[image]["mimeType"] = "image/jpeg" }
            }
            (views[i]["byteOffset"], views[i]["byteLength"]) = (packed.count, piece.count)
            packed += piece
            packed += Data(repeating: 0, count: -packed.count & 3)
        }
        if !images.isEmpty { root["images"] = images }
        (root["bufferViews"], root["buffers"]) = (views, [["byteLength": packed.count]])
        var text = try JSONSerialization.data(withJSONObject: root)
        text += Data(repeating: 0x20, count: -text.count & 3)
        var file = Data()
        for word in [0x4654_6C67, 2, 28 + text.count + packed.count, text.count, 0x4E4F_534A] { withUnsafeBytes(of: UInt32(word).littleEndian) { file.append(contentsOf: $0) } }
        file += text
        for word in [packed.count, 0x004E_4942] { withUnsafeBytes(of: UInt32(word).littleEndian) { file.append(contentsOf: $0) } }
        return (file + packed, low, high)
    }

    /// The size without the few points that a scan catches far away, through a window or in a mirror.
    private func box(_ place: Matrix) -> (SIMD3<Float>, SIMD3<Float>) {
        let step = parts.reduce(0) { $0 + $1.points.count } / 200_000 + 1
        let points = parts.flatMap { part in stride(from: 0, to: part.points.count, by: step).map { place.apply(part.points[$0]) } }
        var low = SIMD3<Float>(), high = low
        for axis in 0 ..< 3 {
            let line = points.map { $0[axis] }.sorted(), last = Float(line.count - 1)
            (low[axis], high[axis]) = (line[Int((last * 0.005).rounded())], line[Int((last * 0.995).rounded())])
        }
        return (low, high)
    }
}

nonisolated extension GLB.Part {
    /// Only what lies below a height. Triangles across it are cut, because one can be a whole wall.
    func below(_ top: Float) -> GLB.Part {
        var out = GLB.Part(points: points, spots: spots, tints: tints, corners: [], color: color, image: image)
        for i in stride(from: 0, to: corners.count, by: 3) {
            let triangle = corners[i ..< i + 3].map(Int.init), inside = triangle.map { points[$0].y <= top }
            if inside.allSatisfy(\.self) { out.corners += triangle.map(UInt32.init); continue }
            guard inside.contains(true) else { continue }
            var ring: [UInt32] = []
            for j in 0 ..< 3 {
                let a = triangle[j], b = triangle[(j + 1) % 3]
                if inside[j] { ring.append(UInt32(a)) }
                guard inside[j] != inside[(j + 1) % 3] else { continue }
                let part = (top - points[a].y) / (points[b].y - points[a].y)
                ring.append(UInt32(out.points.count))
                out.points.append(points[a] + (points[b] - points[a]) * part)
                if !spots.isEmpty { out.spots.append(spots[a] + (spots[b] - spots[a]) * part) }
                if !tints.isEmpty { out.tints.append(tints[a] + (tints[b] - tints[a]) * part) }
            }
            for j in 1 ..< ring.count - 1 { out.corners += [ring[0], ring[j], ring[j + 1]] }
        }
        return out
    }
}

/// Four by four, column by column.
nonisolated private struct Matrix {
    var values: [Float] = [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1]

    init() {}
    init(turn: Float) { values = [cos(turn), 0, -sin(turn), 0, 0, 1, 0, 0, sin(turn), 0, cos(turn), 0, 0, 0, 0, 1] }
    init(_ matrix: [Float]?, _ move: [Float]?, _ turn: [Float]?, _ scale: [Float]?) {
        if let matrix, matrix.count == 16 { values = matrix; return }
        if let q = turn, q.count == 4 {
            let (x, y, z, w) = (q[0], q[1], q[2], q[3])
            values = [1 - 2 * (y * y + z * z), 2 * (x * y + z * w), 2 * (x * z - y * w), 0, 2 * (x * y - z * w), 1 - 2 * (x * x + z * z), 2 * (y * z + x * w), 0,
                      2 * (x * z + y * w), 2 * (y * z - x * w), 1 - 2 * (x * x + y * y), 0, 0, 0, 0, 1]
        }
        if let scale, scale.count == 3 { for column in 0 ..< 3 { for row in 0 ..< 3 { values[column * 4 + row] *= scale[column] } } }
        if let move, move.count == 3 { values.replaceSubrange(12 ..< 15, with: move) }
    }

    static func * (a: Matrix, b: Matrix) -> Matrix {
        var out = Matrix()
        for column in 0 ..< 4 { for row in 0 ..< 4 { out.values[column * 4 + row] = (0 ..< 4).reduce(Float.zero) { $0 + a.values[$1 * 4 + row] * b.values[column * 4 + $1] } } }
        return out
    }

    func apply(_ p: SIMD3<Float>) -> SIMD3<Float> {
        SIMD3(values[0] * p.x + values[4] * p.y + values[8] * p.z + values[12], values[1] * p.x + values[5] * p.y + values[9] * p.z + values[13],
              values[2] * p.x + values[6] * p.y + values[10] * p.z + values[14])
    }

    var mirrors: Bool {
        let m = values
        return m[0] * (m[5] * m[10] - m[6] * m[9]) - m[4] * (m[1] * m[10] - m[2] * m[9]) + m[8] * (m[1] * m[6] - m[2] * m[5]) < 0
    }
}

nonisolated private extension Array {
    func at(_ i: Int) -> Element? { indices.contains(i) ? self[i] : nil }
}
