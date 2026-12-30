import SwiftUI

/// The hub in the middle and its spokes around it, in up to three rings so that they never touch. As `around` in server/web/manage.js.
nonisolated struct Star {
    var hub: CGPoint
    var spots: [CGPoint]
    var angles: [Double] // where each one stands, seen from the hub
    var size, hubSize: CGFloat

    init(_ count: Int, in space: CGSize) {
        let rings: [CGFloat] = count <= 8 ? [1] : count <= 18 ? [1, 0.64] : [1, 0.76, 0.52]
        let size: CGFloat = [54, 38, 30][rings.count - 1], middle = CGPoint(x: space.width / 2, y: space.height / 2 - 14)
        let across = min(middle.x - size / 2 - 20, space.height * 0.75), up = middle.y - size / 2 - 30, hub = count == 1 ? CGPoint(x: middle.x, y: middle.y - up / 2) : middle // one spoke stands below the hub, the two of them in the middle
        angles = (0 ..< count).map { (Double($0) + 0.5) / Double(count) * 2 * .pi - .pi / 2 }
        spots = angles.enumerated().map { i, angle in
            let far = rings[i % rings.count]
            return CGPoint(x: hub.x + CGFloat(cos(angle)) * across * far, y: hub.y + CGFloat(sin(angle)) * up * far)
        }
        var nearest = CGFloat.infinity
        for i in spots.indices { for j in spots.indices where j > i { nearest = min(nearest, hypot(spots[i].x - spots[j].x, spots[i].y - spots[j].y)) } }
        (self.hub, self.size, hubSize) = (hub, max(1, min(size, nearest - 2)), size * 1.1 + 24)
    }
}

nonisolated extension Nodes.Node {
    /// The picture for a place, from the name that people gave it.
    var picture: String {
        if id == 0 { return "server.rack" }
        let places = [("xưởng|nhà máy|factory|plant|workshop", "gearshape.2.fill"), (#"(^|\s)kho(\s|$)|warehouse|depot"#, "shippingbox.fill"), ("văn phòng|công ty|chi nhánh|cửa hàng|quán|office|branch|company|shop|store", "building.2.fill"), ("vườn|trang trại|garden|farm", "tree.fill")]
        return places.first { name.precomposedStringWithCanonicalMapping.range(of: $0.0, options: [.regularExpression, .caseInsensitive]) != nil }?.1 ?? "house.fill"
    }

    /// The colours of the map. A sign goes with them wherever something needs a look.
    static func paint(_ state: String) -> Color {
        switch state {
        case "good": Color(light: 0x2F8A50, dark: 0x58BD7C)
        case "trouble": Color(light: 0xE0A02C, dark: 0xF0BD55)
        case "lost": Color(light: 0xC23B2C, dark: 0xF0705F)
        case "waiting": Color(light: 0x5A79B0, dark: 0x8EABDC)
        default: Color(light: 0x6F7787, dark: 0x9AA2B1)
        }
    }
}

/// A picture, a name and a value, in a ring that is as full as `part` of 100.
nonisolated struct Figure { var symbol, name, text: String; var part: Double; var wrong = false }

struct FigureRing: View {
    var one: Figure

    var body: some View {
        let paint = Nodes.Node.paint(one.wrong ? "trouble" : "good")
        VStack(spacing: 2) {
            VStack(spacing: 2) {
                Image(systemName: one.symbol).font(.subheadline).foregroundStyle(Color.muted)
                Text(verbatim: one.text).font(one.text.count > 7 ? .caption : .subheadline).fontWeight(.semibold).foregroundStyle(one.wrong ? Color.alertText : .primary).lineLimit(1).minimumScaleFactor(0.7)
            }
            .padding(6).frame(width: 78, height: 78)
            .background { Circle().inset(by: 2.5).fill(Color.page).stroke(paint.opacity(0.22), lineWidth: 5) }
            .overlay { Circle().inset(by: 2.5).trim(to: max(0.01, min(1, one.part / 100))).stroke(paint, style: StrokeStyle(lineWidth: 5, lineCap: .round)).rotationEffect(.degrees(-90)) }
            Text(verbatim: one.name).font(.caption).foregroundStyle(Color.muted).lineLimit(1).fixedSize()
        }
        .dynamicTypeSize(...DynamicTypeSize.xxLarge) // shortcut: a ring doesn't grow, so larger text stops here; the lists of a page have what matters at any size
        .accessibilityElement(children: .ignore).accessibilityLabel("\(one.name), \(one.text)")
    }
}

/// A round picture in the colour of a state. No state is the hub, which keeps the colour of the logo.
struct Disc: View {
    static let blue = Color(light: 0x305390, dark: 0x305390)
    var symbol, state: String
    var size: CGFloat

    var body: some View {
        let paint = Nodes.Node.paint(state), waiting = state == "waiting"
        Image(systemName: symbol).font(.system(size: size * 0.38, weight: .medium))
            .foregroundStyle(state.isEmpty ? .white : waiting ? paint : state == "trouble" ? Color(light: 0x38260A, dark: 0x38260A) : Color.onAccent)
            .frame(width: size, height: size)
            .background(state.isEmpty ? Self.blue : waiting ? Color.card : paint, in: .circle)
            .overlay { if waiting { Circle().strokeBorder(paint, style: StrokeStyle(lineWidth: 2, dash: [5, 4])) } }
    }
}

/// The small sign on a round picture, so that a colour never stands alone.
struct Flag: View {
    var symbol, state: String
    var own = false // the colour is the state's own, not a warning's

    var body: some View {
        let fresh = symbol == "arrow.down"
        Image(systemName: symbol).font(.system(size: 11, weight: .bold)).foregroundStyle(fresh ? .white : own ? Monitor.Row.colour(state) : state == "lost" ? Monitor.Row.red : Color.alertText)
            .frame(width: 24, height: 24).background(fresh ? Disc.blue : Color.card, in: .circle)
            .overlay { Circle().strokeBorder(fresh ? Color.card : Nodes.Node.paint(own || state == "lost" ? state : "trouble"), lineWidth: 2) }
            .offset(x: 6, y: -6)
    }
}

struct StarMap: View {
    var nodes: [Nodes.Node] // the hub first
    var sensors: [Nodes.Sensor]
    var monitor: Monitor? // nil until the cameras are known
    @Binding var chosen: Int?
    var only: String // the state that is lit up, or none
    var add: () -> Void
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let node = nodes.first { $0.id == chosen }, figures = node.map(figures) ?? []
        GeometryReader { place in
            let size = place.size, spokes = Array(nodes.dropFirst()), star = Star(max(1, spokes.count), in: size)
            let at = node.map { one in spokes.firstIndex { $0.id == one.id }.map { star.spots[$0] } ?? star.hub } ?? .zero, scale: CGFloat = (node?.id ?? 0) > 0 ? 1.3 : 1
            ZStack {
                Color.clear.contentShape(.rect).onTapGesture { chosen = nil }.accessibilityHidden(true)
                ZStack {
                    sky(star, spokes).opacity(node == nil ? 1 : 0).accessibilityHidden(true)
                    if let hub = nodes.first { orb(hub, star.hub, star.hubSize, 0) }
                    ForEach(spokes.indices, id: \.self) { i in
                        let x = star.spots[i].x, room = min(120, 2 * min(x, size.width - x) - 8)
                        orb(spokes[i], star.spots[i], star.size, spokes.count > 8 && spokes[i].state == "good" ? 0 : room)
                    }
                    if spokes.isEmpty, node == nil {
                        Button(action: add) { Disc(symbol: "plus", state: "waiting", size: star.size) }.buttonStyle(.plain).accessibilityLabel("Thêm nhà").position(star.spots[0])
                    }
                }
                .scaleEffect(scale, anchor: .topLeading)
                .offset(node == nil ? .zero : CGSize(width: size.width / 2 - at.x * scale, height: size.height / 2 - at.y * scale))
                ForEach(figures.indices, id: \.self) { i in
                    let angle = Double(i) / Double(figures.count) * 2 * .pi - .pi / 2, far = min(size.width / 2 - 42, size.height / 2 - 58, 190)
                    FigureRing(one: figures[i]).position(x: size.width / 2 + CGFloat(cos(angle)) * far, y: size.height / 2 + CGFloat(sin(angle)) * far)
                        .transition(reduceMotion ? .opacity : .asymmetric(insertion: .scale(scale: 0.2).combined(with: .opacity).animation(.spring(duration: 0.45, bounce: 0.3).delay(Double(i) * 0.045)), removal: .opacity))
                }
            }
        }
        .frame(height: node == nil ? 420 : figures.isEmpty ? 160 : 384)
        .clipped()
        .dynamicTypeSize(...DynamicTypeSize.xxLarge) // shortcut: the rings don't grow, so larger text stops here; the page of each place has the same figures at any size
        .accessibilityElement(children: .contain).accessibilityLabel("Sơ đồ Hub và các Spoke")
    }

    // MARK: The places

    private func orb(_ node: Nodes.Node, _ at: CGPoint, _ size: CGFloat, _ room: CGFloat) -> some View {
        let shown = chosen == nil ? only.isEmpty || only == node.state ? 1 : 0.18 : chosen == node.id ? 1 : 0
        return Button { chosen = chosen == node.id ? nil : node.id } label: {
            Disc(symbol: node.picture, state: node.id == 0 ? "" : node.state, size: size)
                .contentShape(Circle().inset(by: min(0, (size - 44) / 2))) // never less than 44 to press
                .overlay(alignment: .topTrailing) { if let badge = badge(node) { Flag(symbol: badge, state: node.state) } }
                .overlay(alignment: .top) {
                    if room > 0, chosen == nil {
                        Text(node.name).font(.caption.weight(.semibold)).multilineTextAlignment(.center).lineLimit(2).frame(width: room).fixedSize(horizontal: false, vertical: true).offset(y: size + 8)
                    }
                }
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(node.title), \(node.words)").accessibilityAddTraits(chosen == node.id ? .isSelected : [])
        .opacity(shown).allowsHitTesting(shown > 0).accessibilityHidden(shown == 0)
        .position(at)
    }

    private func badge(_ node: Nodes.Node) -> String? {
        if ["lost", "trouble", "locked"].contains(node.state) { return node.condition.1 }
        if node.version == "failed" || node.system?.version == "failed" { return "arrow.triangle.2.circlepath" }
        if monitor?.wrong(at: node.id).isEmpty == false { return "web.camera" }
        if sensors.contains(where: { $0.node == node.id && $0.alarming }) { return "waveform.path.ecg" }
        return ["waiting", "updating"].contains(node.version) || node.systemBehind ? "arrow.down" : nil
    }

    // MARK: The figures around the chosen one

    private func figures(_ node: Nodes.Node) -> [Figure] {
        guard node.online else { return [] }
        let spokes = nodes.dropFirst(), there = spokes.count { $0.online }, x = node.health
        func one(_ symbol: String, _ name: String, _ value: Double?, _ limit: Double, _ text: (Double?) -> String, _ share: Double = 1) -> Figure? { value.map { Figure(symbol: symbol, name: name, text: text($0), part: $0 * share, wrong: $0 >= limit) } }
        var list = [one("cpu", tr("Bộ xử lý"), x?.cpu, 90, Nodes.percent), one("memorychip", tr("Bộ nhớ"), x?.memory, 90, Nodes.percent), one("internaldrive", tr("Ổ đĩa"), x?.disk, 90, Nodes.percent), one("thermometer.medium", tr("Nhiệt độ"), x?.temperature, 80, Nodes.degrees)].compactMap(\.self)
        if node.id > 0 { list += [one("gauge.with.needle", tr("Trả lời"), node.delay, 500, Monitor.delay, 0.2)].compactMap(\.self) }
        if node.id == 0, let monitor { list.append(Figure(symbol: "waveform.path.ecg", name: tr("Đang nhận"), text: Monitor.speed(monitor.cameras.compactMap(\.video).reduce(0, +)), part: 100)) }
        if node.id == 0, !spokes.isEmpty { list.append(Figure(symbol: "wifi.router", name: tr("Đang nối"), text: "\(there)/\(spokes.count)", part: Double(there) / Double(spokes.count) * 100)) }
        let lost = monitor?.wrong(at: node.id).count { $0.state == "lost" } ?? 0
        return list + [Figure(symbol: "web.camera", name: "Camera", text: lost > 0 ? "\(node.cameras - lost)/\(node.cameras)" : node.cameras.formatted(), part: lost > 0 ? Double(node.cameras - lost) / Double(max(1, node.cameras)) * 100 : 100, wrong: lost > 0)]
    }

    // MARK: What moves behind them

    /// Dots run to the hub while a spoke is connected, a lost one has a broken line.
    private func sky(_ star: Star, _ spokes: [Nodes.Node]) -> some View {
        let only = only, still = reduceMotion
        return TimelineView(.animation(minimumInterval: 1 / 30, paused: still || chosen != nil)) { time in
            let now = still ? 0 : time.date.timeIntervalSinceReferenceDate
            Canvas { context, _ in Self.draw(&context, star, spokes, only, now, still) }
        }
    }

    private nonisolated static func draw(_ context: inout GraphicsContext, _ star: Star, _ spokes: [Nodes.Node], _ only: String, _ now: Double, _ still: Bool) {
        let turn = .pi / Double(max(1, spokes.count))
        for i in star.spots.indices {
            let node = i < spokes.count ? spokes[i] : nil, state = node?.state ?? "waiting", at = star.spots[i], paint = Nodes.Node.paint(state)
            let distance = hypot(star.hub.x - at.x, star.hub.y - at.y), from = star.size / 2 + 6, to = distance - star.hubSize / 2 - 15, half = (from + to) / 2
            context.opacity = only.isEmpty || only == state ? 1 : 0.18
            func point(_ far: CGFloat) -> CGPoint { CGPoint(x: at.x + (star.hub.x - at.x) / distance * far, y: at.y + (star.hub.y - at.y) / distance * far) }
            func stroke(_ a: CGFloat, _ b: CGFloat, _ style: StrokeStyle, _ strength: Double = 1) {
                guard b > a else { return }
                context.stroke(Path { $0.move(to: point(a)); $0.addLine(to: point(b)) }, with: .color(paint.opacity(strength)), style: style)
            }
            if state == "lost" {
                stroke(from, half - 11, StrokeStyle(lineWidth: 3, lineCap: .round))
                stroke(half + 11, to, StrokeStyle(lineWidth: 3, lineCap: .round))
                let x = point(half)
                context.stroke(Path { $0.move(to: CGPoint(x: x.x - 5, y: x.y - 5)); $0.addLine(to: CGPoint(x: x.x + 5, y: x.y + 5)); $0.move(to: CGPoint(x: x.x + 5, y: x.y - 5)); $0.addLine(to: CGPoint(x: x.x - 5, y: x.y + 5)) }, with: .color(paint), style: StrokeStyle(lineWidth: 3, lineCap: .round))
            } else if node?.online == true {
                let pace = state == "trouble" ? 3.2 : 1.6
                stroke(from, to, StrokeStyle(lineWidth: 5, lineCap: .round), 0.28)
                stroke(from, to, StrokeStyle(lineWidth: 5, lineCap: .round, dash: [0.1, 23.9], dashPhase: 24 - now.truncatingRemainder(dividingBy: pace) / pace * 24))
            } else { stroke(from, to, StrokeStyle(lineWidth: 2, lineCap: .round, dash: [3, 8])) }

            // What each one breathes out; a lost one calls.
            func circle(_ scale: Double) -> Path { let r = star.size / 2 * scale; return Path(ellipseIn: CGRect(x: at.x - r, y: at.y - r, width: 2 * r, height: 2 * r)) }
            if state == "lost" {
                let part = still ? 0.55 : min(1, now.truncatingRemainder(dividingBy: 2.4) / 1.92)
                context.stroke(circle(0.8 + 0.9 * part), with: .color(paint.opacity(0.8 * (1 - part))), lineWidth: 2)
            } else if !["waiting", "locked"].contains(state) {
                let pace = state == "trouble" ? 1.4 : 3.2, wave = still ? 0 : (1 - cos(now / pace * 2 * .pi)) / 2
                context.fill(circle(1.24 + 0.16 * wave), with: .color(paint.opacity(0.22 - 0.12 * wave)))
            }

            // One piece of the ring around the hub for each spoke.
            guard node != nil else { continue }
            let gap = 0.05
            let arc = Path { $0.addArc(center: star.hub, radius: star.hubSize / 2 + 8, startAngle: .radians(star.angles[i] - turn + gap), endAngle: .radians(star.angles[i] + turn - gap), clockwise: false) }
            context.stroke(arc, with: .color(paint), style: StrokeStyle(lineWidth: 6, lineCap: .round, dash: state == "waiting" ? [1, 9] : []))
        }
    }
}
