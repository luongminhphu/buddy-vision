import UIKit

/// A made-up home that answers like the server does. App Review and curious people can try
/// everything in it without owning a camera.
final class DemoHome {
    let user = User(id: 1, provider: "google", principal: "demo@example.com", role: .admin, name: "Khách xem thử", protected: true)
    private var users: [User]
    private var cameras = [
        Camera(id: "gate", name: "Cổng", url: "http://192.168.1.21/onvif/device_service", username: "admin"),
        Camera(id: "yard", name: "Sân trước", url: "http://192.168.1.22/onvif/device_service", username: "admin"),
        Camera(id: "living", name: "Phòng khách", url: "http://192.168.1.23:2020/onvif/device_service", username: "buddy"),
    ]
    private let makers = ["gate": ("Hikvision", "DS-2CD2143"), "yard": ("Dahua", "IPC-HFW2431"), "living": ("TP-Link", "Tapo C225")]
    private var map = HouseMap()
    private var questions = [
        Question(id: 1, text: "Cổng đã đóng chưa?", cameraId: "gate", everyMinutes: 15, answer: "Cổng đã đóng.", state: "yes", answeredAt: DemoHome.ago(4)),
        Question(id: 2, text: "Xe đã về chưa?", cameraId: "yard", everyMinutes: 30, answer: "Chưa thấy xe trong sân.", state: "no", answeredAt: DemoHome.ago(12)),
    ]
    private var watches = [
        Watch(id: 1, name: "Cổng", cameraId: "gate"),
        Watch(id: 2, kind: "light", name: "Đèn sân", cameraId: "yard", minutes: 30, from: "05:30", to: "18:00"),
        Watch(id: 3, kind: "delivery", name: "Trước cổng", cameraId: "gate", from: "07:00", to: "21:00"),
    ]
    private var alerts = [
        HouseAlert(id: 2, text: "Đèn sân đang bật hơn 30 phút", kind: "light", cameraId: "yard", cameraName: "Sân trước", at: DemoHome.ago(1), takenBy: "", endedAt: 0),
        HouseAlert(id: 1, text: "Có thể là người giao hàng ở Trước cổng", kind: "delivery", cameraId: "gate", cameraName: "Cổng", at: DemoHome.ago(130), takenBy: "An", endedAt: DemoHome.ago(100)),
    ]
    private var layout = Layout()
    private var options: [String: [CameraOption]] = [:]
    private let started = Date()

    init() {
        if ProcessInfo.processInfo.arguments.contains("-dark") { layout.theme = "dark" }
        users = [user, User(id: 2, provider: "entra", principal: "8f14e45f-ceea-467f-a1d2-1c3b5a7e9f00", role: .operate, name: "An", protected: false),
                 User(id: 3, provider: "google", principal: "ba@example.com", role: .viewer, name: "Bà", protected: false)]
        map.addRoom(width: 5, length: 6)
        map.addRoom(width: 4, length: 6)
        map.surfaces += [
            Self.box("door", 0.95, 2.1, 0.14, x: 1.4, z: 3), Self.box("door", 0.9, 2.1, 0.14, x: 5.05, z: 1.2, turned: true),
            Self.box("window", 1.6, 1.1, 0.14, x: 3.6, z: -3, y: 1.5), Self.box("window", 1.4, 1.1, 0.14, x: 7.1, z: -3, y: 1.5),
            Self.box("object", 2.1, 0.75, 0.9, x: 2.2, z: -0.6), Self.box("object", 1.1, 0.4, 0.6, x: 2.2, z: 0.7),
            Self.box("object", 1.6, 0.5, 2, x: 7.6, z: -1.6), Self.box("object", 0.6, 1.9, 1.4, x: 8.7, z: 1.6),
        ]
        map.pins = [.init(cameraId: "gate", x: 4.6, y: 2.5, z: -3.4, heading: -20, view: 95, range: 3.5),
                    .init(cameraId: "yard", x: -0.4, y: 2.8, z: 2.8, heading: 100, view: 100, range: 3.5),
                    .init(cameraId: "living", x: 0.4, y: 2.2, z: -2.6, heading: -145, view: 85, range: 5)]
        for camera in cameras { options[camera.id] = Self.options(for: camera.id) }
    }

    private static func box(_ kind: String, _ width: Float, _ height: Float, _ depth: Float, x: Float, z: Float, y: Float? = nil, turned: Bool = false) -> HouseMap.Surface {
        let axes: [Float] = turned ? [0, 0, -1, 0, 0, 1, 0, 0, 1, 0, 0, 0] : [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0]
        return .init(kind: kind, size: [width, height, depth], transform: axes + [x, y ?? height / 2, z, 1])
    }

    private static func ago(_ minutes: Int) -> Int { Int(Date().timeIntervalSince1970) - minutes * 60 }

    private struct Fields: Decodable {
        var id, value, text, cameraId, name, url, username, provider, principal: String?
        var role: Role?
        var everyMinutes: Int?
    }

    func answer(_ method: String, _ path: String, _ body: Data?) throws -> Data {
        let parts = path.split(separator: "?")[0].split(separator: "/").dropFirst().map(String.init) // without "api"
        let fields = body.flatMap { try? JSONDecoder().decode(Fields.self, from: $0) }
        func json(_ value: some Encodable) throws -> Data { try JSONEncoder().encode(value) }
        let id = parts.count > 1 ? parts[1] : ""

        switch (method, parts.first, parts.count > 2 ? parts[2] : nil) {
        case ("GET", "cameras", nil) where id.isEmpty: return try json(cameras)
        case ("GET", "cameras", nil):
            let maker = makers[id] ?? ("Camera", "Mẫu chung")
            return try json(CameraDetail(info: .init(manufacturer: maker.0, model: maker.1, firmware: "1.0", serial: "DEMO"),
                                         profiles: [.init(token: "main", name: "Chính", width: 1920, height: 1080)], ptz: id == "living"))
        case ("GET", "cameras", "snapshot"): return picture(cameras.first { $0.id == id }?.name ?? "", of: id)
        case ("GET", "cameras", "presets"): return try json([Choice(value: "1", label: "Cửa chính"), Choice(value: "2", label: "Sofa")])
        case ("GET", "cameras", "options"): return try json(options[id] ?? [])
        case ("PUT", "cameras", "options"):
            if let i = options[id]?.firstIndex(where: { $0.id == fields?.id }), options[id]?[i].kind != "action", let value = fields?.value { options[id]?[i].value = value }
        case ("POST", "cameras", nil):
            let camera = Camera(id: UUID().uuidString, name: fields?.name ?? "", url: fields?.url ?? "", username: fields?.username ?? "")
            cameras.append(camera)
            options[camera.id] = Self.options(for: "")
            return try json(camera)
        case ("PUT", "cameras", nil):
            guard let i = cameras.firstIndex(where: { $0.id == id }) else { break }
            cameras[i] = Camera(id: id, name: fields?.name ?? "", url: fields?.url ?? "", username: fields?.username ?? "")
            return try json(cameras[i])
        case ("DELETE", "cameras", _):
            cameras.removeAll { $0.id == id }
            map.pins.removeAll { $0.cameraId == id }
        case ("GET", "map", _): return try json(map)
        case ("PUT", "map", _): if let body { map = try JSONDecoder().decode(HouseMap.self, from: body) }
        case ("GET", "layout", _): return try json(layout)
        case ("PUT", "layout", _): if let body { layout = try JSONDecoder().decode(Layout.self, from: body) }
        case ("GET", "events", "picture"):
            let camera = events.first { String($0.id) == id }
            return picture(camera?.cameraName ?? "", of: camera?.cameraId ?? "")
        case ("GET", "events", _):
            let query = Dictionary((URLComponents(string: path)?.queryItems ?? []).map { ($0.name, $0.value ?? "") }) { $1 }
            return try json(query["before"] != nil ? [] : events.filter {
                (query["camera"] ?? $0.cameraId) == $0.cameraId && (query["kind"] ?? $0.kind) == $0.kind && $0.at < (query["until"].flatMap { Int($0) } ?? .max)
            })
        case ("GET", "questions", _): return try json(Questions(enabled: true, questions: questions))
        case ("POST", "questions", nil):
            questions.append(Question(id: (questions.map(\.id).max() ?? 0) + 1, text: fields?.text ?? "", cameraId: fields?.cameraId ?? "", everyMinutes: fields?.everyMinutes ?? 0))
        case ("POST", "questions", _):
            if let i = questions.firstIndex(where: { String($0.id) == id }) {
                (questions[i].answer, questions[i].state, questions[i].answeredAt) = ("Đây là câu trả lời mẫu.", "unknown", Self.ago(0))
            }
        case ("DELETE", "questions", _): questions.removeAll { String($0.id) == id }
        case ("GET", "watches", _): return try json(watches)
        case ("POST", "watches", _), ("PUT", "watches", _):
            guard let body, var watch = try? JSONDecoder().decode(Watch.self, from: body) else { break }
            if let i = watches.firstIndex(where: { $0.id == watch.id }) { watches[i] = watch } else {
                watch.id = (watches.map(\.id).max() ?? 0) + 1
                watches.append(watch)
            }
        case ("DELETE", "watches", _): watches.removeAll { String($0.id) == id }
        case ("GET", "alerts", _): return try json(alerts)
        case ("POST", "alerts", _): if let i = alerts.firstIndex(where: { String($0.id) == id }) { (alerts[i].takenBy, alerts[i].mine) = ("Bạn", true) }
        case ("DELETE", "alerts", _): if let i = alerts.firstIndex(where: { String($0.id) == id }) { (alerts[i].takenBy, alerts[i].mine) = ("", false) }
        case ("POST", "ask", _): return try json(Answer(answer: "Đây là câu trả lời mẫu. Nhà của bạn sẽ được trả lời từ hình camera thật.", state: "unknown"))
        case ("POST", "discover", _):
            return try json([Found(url: "http://192.168.1.31/onvif/device_service", name: "", model: "ANNKE C800", brand: "annke", added: false),
                             Found(url: "http://192.168.1.32:2020/onvif/device_service", name: "Bếp", model: "Tapo C210", brand: "tapo", added: false),
                             Found(url: cameras.first?.url ?? "http://192.168.1.33/", name: "Cổng", model: "", brand: "hikvision", added: true)])
        case ("GET", "brands", _):
            return try json([Brand(id: "tapo", name: "TP-Link Tapo", account: "Tài khoản camera, không phải tài khoản TP-Link",
                                   steps: ["Mở app Tapo, chọn camera, vào Cài đặt > Cài đặt nâng cao > Tài khoản camera.", "Tạo tên và mật khẩu, rồi nhập đúng tài khoản đó vào Buddy Vision."],
                                   extras: "Sự kiện người, thú cưng, xe từ camera")])
        case ("GET", "users", _): return try json(users)
        case ("POST", "users", nil):
            users.append(User(id: (users.map(\.id).max() ?? 0) + 1, provider: fields?.provider ?? "google", principal: fields?.principal ?? "", role: fields?.role ?? .viewer, name: fields?.principal ?? "", protected: false))
        case ("PUT", "users", _): if let i = users.firstIndex(where: { String($0.id) == id }), let role = fields?.role { users[i].role = role }
        case ("DELETE", "users", _): users.removeAll { String($0.id) == id }
        default: break
        }
        return Data("{}".utf8)
    }

    /// Someone walks from the gate through the yard into the living room, again and again.
    private var events: [CameraEvent] {
        let route = ["gate", "yard", "living"].compactMap { id in cameras.first { $0.id == id } }
        guard !route.isEmpty else { return [] }
        let step = Int(Date().timeIntervalSince(started)) / 50
        return (0 ..< 12).map { i in
            let n = step - i + 1200
            let camera = route[n % route.count]
            return CameraEvent(id: n, cameraId: camera.id, cameraName: camera.name, kind: i > 5 && n % 4 == 0 ? "vehicle" : "person", at: Int(started.timeIntervalSince1970) + (step - i) * 50, picture: true)
        }
    }

    private static func options(for id: String) -> [CameraOption] {
        func option(_ id: String, _ group: String, _ label: String, _ kind: String, _ value: String = "", _ choices: [Choice] = [], confirm: Bool = false) -> CameraOption {
            CameraOption(id: id, group: group, label: label, kind: kind, value: value, min: 0, max: 100, step: 1, choices: choices, confirm: confirm)
        }
        let ai = switch id {
        case "gate": ["Vượt hàng rào ảo", "Xâm nhập vùng", "Phát hiện khuôn mặt"]
        case "yard": ["Nhận diện người", "Nhận diện xe", "Vượt hàng rào ảo (Cổng phụ)"]
        default: [String]()
        }
        return [
            option("brightness", "Hình ảnh", "Độ sáng", "range", "50"),
            option("contrast", "Hình ảnh", "Độ tương phản", "range", "50"),
            option("ir", "Hình ảnh", "Chế độ ngày đêm", "choice", "AUTO", [.init(value: "ON", label: "Ban ngày"), .init(value: "OFF", label: "Ban đêm"), .init(value: "AUTO", label: "Tự động")]),
        ] + ai.map { option($0, "AI trên camera", $0, "toggle", "true") } + [
            option("system/time", "Hệ thống", "Đồng hồ", "action", "", [.init(value: "sync", label: "Đồng bộ giờ với máy chủ")]),
            option("system/reboot", "Hệ thống", "Khởi động lại", "action", "", [.init(value: "reboot", label: "Khởi động lại camera")], confirm: true),
        ]
    }

    /// A simple drawn scene: no real place or person appears in the demo.
    private func picture(_ name: String, of id: String) -> Data {
        let hue = Double(id.unicodeScalars.reduce(0) { $0 + Int($1.value) } % 100) / 100
        let size = CGSize(width: 960, height: 540)
        return UIGraphicsImageRenderer(size: size).jpegData(withCompressionQuality: 0.8) { context in
            UIColor(hue: hue, saturation: 0.25, brightness: 0.75, alpha: 1).setFill()
            context.fill(CGRect(origin: .zero, size: size))
            UIColor(hue: hue, saturation: 0.3, brightness: 0.45, alpha: 1).setFill()
            context.fill(CGRect(x: 0, y: 350, width: 960, height: 190))
            UIColor(white: 0.95, alpha: 1).setFill()
            context.fill(CGRect(x: 330, y: 130, width: 300, height: 220))
            UIColor(hue: hue, saturation: 0.5, brightness: 0.3, alpha: 1).setFill()
            context.fill(CGRect(x: 440, y: 210, width: 80, height: 140))
            ("\(name) · hình mẫu" as NSString).draw(at: CGPoint(x: 28, y: 24), withAttributes: [.font: UIFont.monospacedSystemFont(ofSize: 28, weight: .semibold), .foregroundColor: UIColor.black])
        }
    }
}
