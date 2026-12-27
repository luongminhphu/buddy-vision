// Checks the GLB reader on the machine itself: swiftc -parse-as-library BuddyVision/GLB.swift Tests/scan.swift
import Foundation

/// A 4 by 3 metre room with a floor and one wall that faces it, turned by 20 degrees, half a metre too high and off the middle.
func room() -> Data {
    let floor: [SIMD3<Float>] = [[0, 0, 0], [0, 0, 3], [4, 0, 3], [4, 0, 0]], wall: [SIMD3<Float>] = [[0, 0, 0], [4, 0, 0], [4, 2.5, 0], [0, 2.5, 0]]
    var bytes = Data()
    for p in floor + wall { for v in [p.x, p.y, p.z] { withUnsafeBytes(of: v) { bytes.append(contentsOf: $0) } } }
    for i in [0, 1, 2, 0, 2, 3, 4, 5, 6, 4, 6, 7] as [UInt16] { withUnsafeBytes(of: i) { bytes.append(contentsOf: $0) } }
    let picture = bytes.count
    bytes += Data(repeating: 7, count: 100)
    let half = Float.pi / 18
    let json = """
    {"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":[0]}],"nodes":[{"mesh":0,"rotation":[0,\(sin(half)),0,\(cos(half))],"translation":[5,0.5,-2]}],
    "meshes":[{"primitives":[{"attributes":{"POSITION":0},"indices":1,"material":0}]}],"materials":[{"pbrMetallicRoughness":{"baseColorTexture":{"index":0}}}],
    "textures":[{"source":0}],"images":[{"bufferView":2,"mimeType":"image/png"}],
    "accessors":[{"bufferView":0,"componentType":5126,"count":8,"type":"VEC3"},{"bufferView":1,"componentType":5123,"count":12,"type":"SCALAR"}],
    "bufferViews":[{"buffer":0,"byteLength":96},{"buffer":0,"byteOffset":96,"byteLength":24},{"buffer":0,"byteOffset":\(picture),"byteLength":100}],"buffers":[{"byteLength":\(bytes.count)}]}
    """
    var text = Data(json.utf8)
    text += Data(repeating: 0x20, count: -text.count & 3)
    var file = Data()
    for word in [0x4654_6C67, 2, UInt32(28 + text.count + bytes.count), UInt32(text.count), 0x4E4F_534A] as [UInt32] { withUnsafeBytes(of: word) { file.append(contentsOf: $0) } }
    file += text
    for word in [UInt32(bytes.count), 0x004E_4942] as [UInt32] { withUnsafeBytes(of: word) { file.append(contentsOf: $0) } }
    return file + bytes
}

func near(_ a: SIMD3<Float>, _ b: SIMD3<Float>) -> Bool { let d = a - b; return (d * d).sum().squareRoot() < 0.02 }

@main
enum Check {
    static func main() throws {
        let file = room(), model = try GLB(file)
        precondition(model.parts.count == 1 && model.parts[0].corners.count == 12 && model.parts[0].image == Data(repeating: 7, count: 100))

        let (straight, low, high) = try model.straightened { _ in Data(repeating: 9, count: 10) }
        precondition(near(low, [-2, 0, -1.5]) || near(low, [-1.5, 0, -2]), "\(low)")
        precondition(near(high, [2, 2.5, 1.5]) || near(high, [1.5, 2.5, 2]), "\(high)")
        let again = try GLB(straight).parts[0]
        precondition(again.image == Data(repeating: 9, count: 10))
        precondition(again.points.allSatisfy { $0.y > -0.01 && $0.y < 2.51 && abs($0.x) < 2.01 && abs($0.z) < 2.01 })

        let cut = again.below(1)
        precondition(cut.corners.count == 6 + 9) // the floor, and the wall as one triangle and one four-sided piece
        precondition(cut.corners.allSatisfy { cut.points[Int($0)].y < 1.01 })

        // A damaged file is refused, never read past its end.
        for end in stride(from: 0, to: file.count, by: 7) { precondition((try? GLB(file.prefix(end))) == nil) }
        for i in stride(from: 0, to: file.count, by: 3) { var bad = file; bad[i] ^= 0x15; _ = try? GLB(bad).straightened { _ in nil } }
        print("GLB: every check passed")
    }
}
