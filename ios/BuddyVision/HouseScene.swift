import RealityKit
import SwiftUI

/// The home as a small model you can turn with a finger. Each camera throws a beam over what
/// it sees, and the beam lights up while that camera is detecting something.
struct HouseScene: View {
    var map: HouseMap
    var cameras: [Camera]
    var events: [CameraEvent]
    var selected: String?
    var now: Date
    var lost: Set<String> = []
    /// Off on the home screen, where a swipe has to scroll the page.
    var turns = false
    var onSelect: (String) -> Void

    @Environment(\.colorScheme) private var scheme
    @Environment(Session.self) private var session
    @ScaledMetric(relativeTo: .body) private var textSize = 1.15 // camera names follow the text setting
    @State private var wide = false // the home fills the shorter side, so it always fits

    static let activeFor: TimeInterval = 45
    static let trailFor: TimeInterval = 10 * 60
    private static var names: [String: MeshResource] = [:] // text is slow to shape, and the scene is rebuilt often

    var body: some View {
        RealityView { content in
            content.camera = .virtual
            let root = Entity()
            root.name = "root"
            content.add(root)
            let sun = DirectionalLight()
            sun.light.intensity = 2500
            sun.look(at: .zero, from: [2, 6, 3], relativeTo: nil)
            content.add(sun)
            let camera = PerspectiveCamera()
            camera.name = "camera"
            camera.camera.fieldOfViewOrientation = wide ? .vertical : .horizontal
            // On the home screen the camera names cover the bottom, so the model sits a little higher.
            camera.look(at: turns ? .zero : [0, -0.18, 0.16], from: turns ? [0, 0.85, 0.95] : [0, 0.67, 1.11], relativeTo: nil)
            content.add(camera)
            rebuild(root) // the first update can come before this
        } update: { content in
            guard let root = content.entities.first(where: { $0.name == "root" }) else { return }
            (content.entities.first { $0.name == "camera" } as? PerspectiveCamera)?.camera.fieldOfViewOrientation = wide ? .vertical : .horizontal
            rebuild(root)
        }
        .onGeometryChange(for: Bool.self) { $0.size.width > $0.size.height * 1.5 } action: { wide = $0 }
        .realityViewCameraControls(turns ? .orbit : .none)
        .gesture(SpatialTapGesture().targetedToAnyEntity().onEnded { tap in
            var entity: Entity? = tap.entity
            while let e = entity {
                if map.pins.contains(where: { $0.cameraId == e.name }) { return onSelect(e.name) }
                entity = e.parent
            }
        })
    }

    private func rebuild(_ root: Entity) {
        root.children.removeAll()
        for surface in map.surfaces { if let e = model(surface) { root.addChild(e) } }
        for pin in map.pins { root.addChild(marker(pin)) }
        addTrail(to: root)
        // Whatever its real size, the home fills the same view.
        let (low, high) = map.bounds
        let scale = 1 / max(high.x - low.x, high.z - low.z, 2)
        root.scale = .init(repeating: scale)
        root.position = -(low + high) / 2 * scale
    }

    private func paint(_ color: UIColor, opacity: Float = 1) -> any RealityKit.Material {
        guard opacity < 1 else { return SimpleMaterial(color: color, roughness: 0.9, isMetallic: false) }
        var material = UnlitMaterial(color: color)
        material.blending = .transparent(opacity: .init(floatLiteral: opacity))
        return material
    }

    private func model(_ surface: HouseMap.Surface) -> Entity? {
        guard surface.size.count == 3, surface.transform.count == 16 else { return nil }
        var size = SIMD3(surface.size)
        size = simd_max(abs(size), .init(repeating: surface.kind == "wall" ? 0.08 : 0.1))
        let material: any RealityKit.Material = switch surface.kind {
        case "wall": paint(scheme == .dark ? .systemGray2 : .systemGray, opacity: 0.4)
        case "floor": paint(scheme == .dark ? .systemGray3 : .white)
        case "door", "opening": paint(.systemBrown, opacity: 0.55)
        case "window": paint(.systemTeal, opacity: 0.45)
        default: paint(scheme == .dark ? .systemGray2 : .systemGray4)
        }
        let entity = ModelEntity(mesh: .generateBox(size: size), materials: [material])
        let t = surface.transform
        entity.transform = Transform(matrix: simd_float4x4(
            SIMD4(t[0], t[1], t[2], t[3]), SIMD4(t[4], t[5], t[6], t[7]),
            SIMD4(t[8], t[9], t[10], t[11]), SIMD4(t[12], t[13], t[14], t[15])))
        return entity
    }

    private func latest(_ cameraId: String) -> CameraEvent? {
        events.first { $0.cameraId == cameraId && !lost.contains(cameraId) && now.timeIntervalSince($0.date) < Self.activeFor }
    }

    private func marker(_ pin: HouseMap.Pin) -> Entity {
        let active = latest(pin.cameraId)
        let color = active != nil ? UIColor(Color.alert) : lost.contains(pin.cameraId) ? .systemGray : UIColor(session.accent)
        let group = Entity()
        group.name = pin.cameraId
        group.position = [pin.x, 0, pin.z]
        group.orientation = simd_quatf(angle: pin.heading * .pi / 180, axis: [0, 1, 0])

        let body = ModelEntity(mesh: .generateBox(size: selected == pin.cameraId ? 0.48 : 0.32, cornerRadius: 0.07),
                               materials: [paint(color)])
        body.position.y = pin.y
        // A cube on its corner: the diamond of the app's mark.
        body.orientation = simd_quatf(angle: atan(Float(0.5).squareRoot()), axis: [1, 0, 0]) * simd_quatf(angle: .pi / 4, axis: [0, 0, 1])
        // A finger is much wider than the marker once the home is scaled down.
        body.components.set(CollisionComponent(shapes: [.generateSphere(radius: 0.6)]))
        body.components.set(InputTargetComponent())
        group.addChild(body)

        if let name = cameras.first(where: { $0.id == pin.cameraId })?.name {
            let mesh = Self.names[name] ?? .generateText(name, extrusionDepth: 0.01, font: .systemFont(ofSize: 0.42, weight: .semibold))
            Self.names[name] = mesh
            let text = ModelEntity(mesh: mesh, materials: [UnlitMaterial(color: scheme == .dark ? .white : .black)])
            text.position = [-mesh.bounds.center.x, 0, 0]
            let sign = Entity() // turns on the middle of the name
            sign.position.y = pin.y + 0.4
            sign.scale = .init(repeating: Float(min(textSize, 2.2)))
            // Where the model stands still the names lie flat to the screen; a billboard near the edge looks tilted.
            if turns { sign.components.set(BillboardComponent()) } else {
                sign.orientation = group.orientation.inverse * simd_quatf(angle: -atan2(0.85, 0.95), axis: [1, 0, 0])
            }
            sign.addChild(text)
            group.addChild(sign)
        }
        if let mesh = try? MeshResource.beam(view: pin.view, range: pin.range) {
            let beam = ModelEntity(mesh: mesh, materials: [paint(color, opacity: active == nil ? 0.18 : 0.6)])
            beam.position.y = 0.06
            group.addChild(beam)
        }
        if let active, active.kind == "person" {
            let person = ModelEntity(mesh: .generateBox(size: [0.35, 1.6, 0.35], cornerRadius: 0.17), materials: [paint(UIColor(Color.alert))])
            person.position = [0, 0.85, -pin.range * 0.6]
            group.addChild(person)
        }
        return group
    }

    /// Joins the cameras that saw a person one after another. It shows which area, not the
    /// exact spot: cameras report that someone is there, not where in the picture.
    private func addTrail(to root: Entity) {
        let stops = HouseMap.trail(events: events, pins: map.pins, now: now, within: Self.trailFor)
        for (from, to) in zip(stops, stops.dropFirst()) {
            let steps = max(1, (simd_distance(from, to) / 0.45).rounded())
            for step in stride(from: 0, through: steps, by: 1) {
                let dot = ModelEntity(mesh: .generateBox(size: [0.17, 0.05, 0.17], cornerRadius: 0.02), materials: [paint(UIColor(Color.alert))])
                dot.orientation = simd_quatf(angle: .pi / 4, axis: [0, 1, 0])
                dot.position = simd_mix(from, to, .init(repeating: step / steps))
                root.addChild(dot)
            }
        }
    }
}

extension MeshResource {
    /// A flat fan that opens towards -Z, which is where a heading of 0 looks.
    static func beam(view: Float, range: Float) throws -> MeshResource {
        let steps = 24
        var points: [SIMD3<Float>] = [.zero]
        for i in 0 ... steps {
            let angle = (Float(i) / Float(steps) - 0.5) * view * .pi / 180
            points.append([sin(angle) * range, 0, -cos(angle) * range])
        }
        var mesh = MeshDescriptor()
        mesh.positions = .init(points)
        // Both faces, so that it shows from below too.
        mesh.primitives = .triangles((1 ... steps).flatMap { i in [0, UInt32(i) + 1, UInt32(i), 0, UInt32(i), UInt32(i) + 1] })
        return try generate(from: [mesh])
    }
}

extension HouseMap.Pin {
    /// The middle of what the camera sees.
    var center: SIMD3<Float> {
        let angle = heading * .pi / 180
        return [x - sin(angle) * range * 0.6, 0.15, z - cos(angle) * range * 0.6]
    }
}

extension HouseMap {
    var bounds: (SIMD3<Float>, SIMD3<Float>) {
        var points: [SIMD3<Float>] = pins.flatMap { pin -> [SIMD3<Float>] in
            // The home alone is not enough: a camera may look out over the yard.
            let angle = pin.heading * .pi / 180
            return [SIMD3(pin.x, pin.y, pin.z), SIMD3(pin.x - sin(angle) * pin.range, 0, pin.z - cos(angle) * pin.range)]
        }
        for s in surfaces where s.transform.count == 16 && s.size.count == 3 {
            let t = s.transform
            for dx in [-0.5, 0.5] as [Float] {
                let x = dx * s.size[0]
                points.append([t[12] + t[0] * x, t[13] + t[1] * x, t[14] + t[2] * x])
            }
        }
        guard var low = points.first else { return ([-2, 0, -2], [2, 2, 2]) }
        var high = low
        for p in points { low = simd_min(low, p); high = simd_max(high, p) }
        return (low, high)
    }

    /// Where a person was seen, oldest first, one stop for each change of camera.
    static func trail(events: [CameraEvent], pins: [Pin], now: Date, within: TimeInterval) -> ArraySlice<SIMD3<Float>> {
        var last = ""
        var stops: [SIMD3<Float>] = []
        for event in events.sorted(by: { $0.id < $1.id }) where event.kind == "person" && now.timeIntervalSince(event.date) < within {
            guard event.cameraId != last, let pin = pins.first(where: { $0.cameraId == event.cameraId }) else { continue }
            last = event.cameraId
            stops.append(pin.center)
        }
        return stops.suffix(4)
    }

    /// Adds a plain rectangular room beside what is already there, for phones without LiDAR.
    mutating func addRoom(width: Float, length: Float, height: Float = 2.6) {
        let left = surfaces.isEmpty ? 0 : bounds.1.x + 0.1
        let center = SIMD3<Float>(left + width / 2, 0, 0)
        func wall(_ size: Float, _ offset: SIMD3<Float>, turned: Bool) -> Surface {
            let p = center + offset + [0, height / 2, 0]
            let axes: [Float] = turned ? [0, 0, -1, 0, 0, 1, 0, 0, 1, 0, 0, 0] : [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0]
            return Surface(kind: "wall", size: [size, height, 0], transform: axes + [p.x, p.y, p.z, 1])
        }
        surfaces += [
            wall(width, [0, 0, -length / 2], turned: false), wall(width, [0, 0, length / 2], turned: false),
            wall(length, [-width / 2, 0, 0], turned: true), wall(length, [width / 2, 0, 0], turned: true),
            Surface(kind: "floor", size: [width, length, 0], transform: [1, 0, 0, 0, 0, 0, -1, 0, 0, 1, 0, 0, center.x, 0, 0, 1]),
        ]
    }
}
