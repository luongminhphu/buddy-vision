import UIKit

/// A made-up home that answers like the server does. App Review and curious people can try
/// everything in it without owning a camera.
final class DemoHome {
    private(set) var user = User(id: 1, provider: "google", principal: "demo@example.com", role: .admin, name: tr("Khách xem thử"), protected: true)
    private var users: [User]
    private var cameras = [
        Camera(id: "gate", name: tr("Cổng"), url: "http://192.168.1.21/onvif/device_service", username: "admin", placeId: 5, environment: "outdoor", environmentGuess: ""),
        Camera(id: "yard", name: tr("Sân trước"), url: "http://192.168.1.22/onvif/device_service", username: "admin", placeId: 5, environment: "outdoor", environmentGuess: ""),
        Camera(id: "living", name: tr("Phòng khách"), url: "http://192.168.1.23:2020/onvif/device_service", username: "buddy", placeId: 3, environment: "", environmentGuess: "indoor"),
    ]
    private var places = [
        Place(id: 1, kind: "building", name: tr("Nhà chính")), Place(id: 2, parentId: 1, kind: "floor", name: tr("Tầng 1")),
        Place(id: 3, parentId: 2, kind: "room", name: tr("Phòng sinh hoạt")), Place(id: 4, parentId: 1, kind: "floor", name: tr("Tầng 2")), Place(id: 5, kind: "open", name: tr("Ngoài trời")),
    ]
    private var subjects = [
        Subject(id: 1, kind: "person", name: tr("Ba"), note: tr("Hay mặc áo sơ mi"), auto: true, samples: 6, seen: DemoHome.ago(35), faces: 0, recent: .init(right: 27, all: 30), before: .init(right: 32, all: 40), faceSeen: [1, 2], looks: 3, adminId: 0),
        Subject(id: 2, kind: "vehicle", name: tr("Xe nhà"), note: tr("Xe trắng, 7 chỗ"), auto: true, samples: 12, seen: DemoHome.ago(20)),
        Subject(id: 3, kind: "pet", name: tr("Mực"), samples: 3, seen: DemoHome.ago(1500)),
        Subject(id: 40, kind: "person", name: tr("Bi"), samples: 2, seen: DemoHome.ago(12), faces: 0),
    ]
    private var labels: [Int: [EventLabel]] = [:] // what the person changed, by event
    private let makers = ["gate": ("Hikvision", "DS-2CD2143"), "yard": ("Dahua", "IPC-HFW2431"), "living": ("TP-Link", "Tapo C225")]
    private var map = HouseMap()
    private var scans: [Int: Data] = [:]
    private var questions = [
        Question(id: 1, text: tr("Cổng đã đóng chưa?"), cameraId: "gate", everyMinutes: 15, answer: tr("Cổng đã đóng."), state: "yes", answeredAt: DemoHome.ago(4)),
        Question(id: 2, text: tr("Xe đã về chưa?"), cameraId: "yard", everyMinutes: 30, answer: tr("Chưa thấy xe trong sân."), state: "no", answeredAt: DemoHome.ago(12)),
    ]
    private var watches = [
        Watch(id: 1, name: tr("Cổng"), cameraId: "gate"),
        Watch(id: 2, kind: "light", name: tr("Đèn sân"), cameraId: "yard", minutes: 30, from: "05:30", to: "18:00"),
        Watch(id: 3, kind: "delivery", name: tr("Trước cổng"), cameraId: "gate", from: "07:00", to: "21:00"),
        Watch(id: 4, kind: "route", name: tr("Từ cổng vào sân"), cameraId: "yard", fromCameraId: "gate", minutes: 5, from: "22:00", to: "06:00"),
        Watch(id: 5, kind: "laundry", name: tr("Dây phơi"), cameraId: "yard", fromCameraId: "", from: "08:00", to: "18:00"),
    ]
    private var alerts = [
        HouseAlert(id: 2, text: tr("Đèn sân đang bật hơn 30 phút"), kind: "light", cameraId: "yard", cameraName: tr("Sân trước"), at: DemoHome.ago(1), takenBy: "", endedAt: 0),
        HouseAlert(id: 1, text: tr("Có thể là người giao hàng ở Trước cổng"), kind: "delivery", cameraId: "gate", cameraName: tr("Cổng"), at: DemoHome.ago(130), takenBy: "An", endedAt: DemoHome.ago(100)),
        HouseAlert(id: 3, text: tr("Có vẻ cùng một người đi từ Cổng tới Sân trước, sau khoảng 2 phút"), kind: "route", cameraId: "yard", cameraName: tr("Sân trước"), fromCameraId: "gate", at: DemoHome.ago(640), takenBy: tr("Bà"), endedAt: DemoHome.ago(630)),
    ] + (ProcessInfo.processInfo.environment["CHILD"] == nil ? [] : [HouseAlert(id: 4, text: tr("Có người chưa nhận ra ở cạnh \(tr("Bi")) tại \(tr("Sân trước"))"), kind: "child_stranger", cameraId: "yard", cameraName: tr("Sân trước"), at: DemoHome.ago(24), takenBy: "", endedAt: 0)])
    private var suns = ["yard": [SunArea(name: tr("Dây phơi"), x: 0.08, y: 0.2, w: 0.36, h: 0.3, hours: [.init(from: 540, to: 780)], text: tr("Còn nắng khoảng 2 giờ 30 phút")),
                                 SunArea(name: tr("Chỗ để xe"), x: 0.55, y: 0.5, w: 0.35, h: 0.35, hours: [.init(from: 840, to: 960)], text: tr("Thường có nắng từ khoảng 14:00"))]]
    private var layout = Layout()
    private var passkeys = [Passkeys.Key(id: "k1", name: "Laptop", createdAt: DemoHome.ago(3000), usedAt: DemoHome.ago(200))]
    private var model = "claude-opus-5-6"
    private var rules = Homes.Rules(tellLost: true, lostMinutes: 5, keep: false, kinds: ["person", "vehicle"], days: 7)
    private var ownRules: Homes.Rules?
    private var gadgets = [Gadget(id: 1, name: tr("Đèn sân"), kind: "light", cameraId: "yard", option: "relay/1", on: "active", off: "inactive", isOn: false, offAt: 0, switchedAt: DemoHome.ago(700), problem: "")]
    private let siren = Gadget(id: 0, name: "2", kind: "", cameraId: "gate", option: "relay/2", on: "active", off: "inactive", isOn: false, offAt: 0, switchedAt: 0, problem: "")
    private var rhythm: Rhythm.Choice?
    private lazy var kids: [Child] = {
        @MainActor func seen(_ id: Int, _ camera: String, _ from: Int, _ to: Int, sure: Bool = true, with: String = "", adult: String = "") -> Sighting {
            Sighting(id: id, cameraId: camera, cameraName: cameras.first { $0.id == camera }?.name ?? "", at: Self.ago(from), until: Self.ago(to), sure: sure, with: with, held: false, adult: adult, picture: true)
        }
        let path = [seen(4, "living", 12, 0, with: "known", adult: tr("Ba")), seen(3, "yard", 31, 24, with: "stranger"), seen(2, "yard", 58, 57, sure: false), seen(1, "living", 95, 70)]
        return [Child(id: 40, name: tr("Bi"), note: tr("3 tuổi, cao ngang bàn ăn"), cameras: ["gate": "avoid", "yard": "inside", "living": "inside"], last: path[0], path: path, blind: [])]
    }()
    private lazy var flows = [
        Flow(id: 1, name: tr("Bật đèn sân khi có người buổi tối"), when: .init(kind: "seen", cameras: ["yard"], sees: ["person"]), ifs: [.init(kind: "hours", from: "18:00", to: "06:00"), .init(kind: "gap", minutes: 1)],
             thens: [.init(kind: "switch", gadget: 1, seconds: 300)], lastAt: Self.ago(700), alone: true),
        Flow(id: 2, name: tr("Bé đi học về"), when: .init(kind: "arrival", cameras: ["gate"], child: 40, from: "15:30", to: "17:30", days: [1, 2, 3, 4, 5]), thens: [.init(kind: "notify", text: "{note}")], lastAt: Self.ago(30)),
    ]
    private lazy var counter = Counter(cards: [.init(id: 1, flow: tr("Khách quen tới quầy"), text: tr("Chị Lan: cà phê sữa ít đường"), guess: false, at: Self.ago(1))],
                                       customers: [.init(id: 1, name: tr("Chị Lan"), note: tr("cà phê sữa ít đường"), code: "482160")], used: true, checkin: true)
    private var spots: [Flow.Spot] {
        let outside = cameras.filter { $0.environment != "indoor" }
        return watches.filter { $0.kind == "laundry" }.map { Flow.Spot(id: "rain/\($0.id)", kind: "rain", name: $0.name, cameraId: $0.cameraId, enabled: $0.enabled) }
            + outside.flatMap { camera in (suns[camera.id] ?? []).map { Flow.Spot(id: "sun/\(camera.id)/\($0.name)", kind: "sun", name: $0.name, cameraId: camera.id, enabled: true) } }
    }
    private var shelf: [Flow.Ready] {
        func ready(_ id: String, _ group: String, _ name: String, _ about: String, note: String = "", asks: Bool = false, _ flow: Flow) -> Flow.Ready {
            var flow = flow
            flow.name = name
            return .init(id: id, group: group, name: name, about: about, missing: "", note: note, href: "", child: asks, automation: flow)
        }
        return [
            ready("child-home", "child", tr("Bé đi học về"), tr("Khi cô giáo hoặc người nhà đưa bé từ trường về, app báo bé đã về tới nhà và về cùng ai. Quá giờ mà chưa thấy bé thì app báo ngay. Hôm nào bạn tự đón thì bấm Bỏ qua."),
                  Flow(when: .init(kind: "arrival", cameras: ["gate"], from: "15:30", to: "17:30", days: [1, 2, 3, 4, 5]), thens: [.init(kind: "notify", text: "{note}")])),
            ready("child-avoid", "child", tr("Bé tới khu vực cần tránh"), tr("Khi camera bạn chọn nhận ra bé, như ở bếp, ban công hay cầu thang, app báo ngay. Bật thêm đèn hoặc còi cũng được."), asks: true,
                  Flow(when: .init(kind: "recognised", cameras: ["yard"]), ifs: [.init(kind: "gap", minutes: 5)], thens: [.init(kind: "notify", text: tr("{name} tới khu vực cần tránh, {camera} lúc {time}"))])),
            .init(id: "child-where", group: "child", name: tr("Bé đang ở đâu"), about: tr("Mở trang của bé để xem camera nào vừa thấy bé, và app chắc tới đâu."), missing: "", note: "", href: "#/children"),
            ready("night-indoor", "family", tr("Người lạ trong nhà ban đêm"), tr("Từ 0 giờ tới 6 giờ, camera trong nhà thấy ai không nhận ra là người nhà thì báo ngay. Camera thêm sau cũng được canh."),
                  Flow(when: .init(kind: "stranger", around: "indoor", stays: 0), ifs: [.init(kind: "hours", from: "00:00", to: "06:00"), .init(kind: "gap", minutes: 5)], thens: [.init(kind: "notify", text: tr("Có người lạ hoặc chưa nhận ra ở {camera} lúc {time}"))])),
            ready("night-outdoor", "family", tr("Người lảng vảng ngoài nhà ban đêm"), tr("Từ 0 giờ tới 6 giờ, người app không nhận ra ở quanh một camera ngoài trời từ 20 phút thì báo, kể cả khi họ đi ra rồi quay lại."),
                  Flow(when: .init(kind: "stranger", around: "outdoor", stays: 20), ifs: [.init(kind: "hours", from: "00:00", to: "06:00"), .init(kind: "gap", minutes: 30)], thens: [.init(kind: "notify", text: tr("Có người lảng vảng ở {camera} lúc {time}"))])),
            .init(id: "rain", group: "family", name: tr("Mưa khi đồ còn phơi"), about: tr("AI nhìn chỗ phơi trong giờ bạn chọn. Có vẻ đang mưa mà đồ còn phơi thì cả nhà được báo để cất."), missing: "", note: "", href: "#/settings/weather"),
            ready("sun", "family", tr("Chỗ phơi bắt đầu có nắng"), tr("Khi nắng tới chỗ bạn đã vẽ trên camera thì nhắc mang đồ ra phơi. Không cần AI."),
                  Flow(when: .init(kind: "weather", becomes: "sun", spots: spots.first { $0.kind == "sun" }.map { [$0.id] }), ifs: [.init(kind: "gap", minutes: 60)], thens: [.init(kind: "notify", text: tr("{name} bắt đầu có nắng lúc {time}"))])),
            ready("regular", "cafe", tr("Khách quen tới quầy"), tr("Khách đọc mã 6 số, nhân viên bấm tên, hoặc camera nhận ra khuôn mặt khách đã đồng ý. Quầy thấy ngay tên khách và món quen để chuẩn bị."),
                  Flow(when: .init(kind: "checkin"), thens: [.init(kind: "screen", text: "{name}: {note}", minutes: 10)])),
            ready("closed", "shop", tr("Có người sau giờ đóng cửa"), tr("Từ 22 giờ tới 6 giờ sáng, thấy người trong cửa hàng thì báo ngay."),
                  Flow(when: .init(kind: "seen", cameras: ["gate"], sees: ["person"]), ifs: [.init(kind: "hours", from: "22:00", to: "06:00"), .init(kind: "gap", minutes: 10)], thens: [.init(kind: "notify", text: tr("Có người ở {camera} lúc {time}, sau giờ đóng cửa"))])),
        ]
    }
    private lazy var clouds = Clouds(askCode: false, password: false, plan: plan, clouds: [.init(kind: "google", name: "Google Drive", ready: true, clientId: "123-mau.apps.googleusercontent.com", redirect: "https://nha.example/auth/google/callback"),
                                                                                           .init(kind: "onedrive", name: "OneDrive", redirect: "https://nha.example/auth/entra/callback"), .init(kind: "s3", name: "S3")])
    private var linked = true // Claude on a computer
    private var plan = Backups.Plan(on: true, hour: 3, weekday: -1, keep: 7)
    private var spokes = [Spoke(id: 1, name: tr("Nhà nghỉ Đà Lạt"), online: false, host: "raspberrypi", networks: ["192.168.5.0/24"], cameras: 0, joinedAt: DemoHome.ago(9000), lastSeen: DemoHome.ago(45), link: "", card: true),
                          Spoke(id: 2, name: tr("Xưởng"), online: true, host: "raspberrypi", networks: ["192.168.8.0/24"], cameras: 0, joinedAt: DemoHome.ago(20000), lastSeen: DemoHome.ago(0), link: "", card: true)]
    private var sensors = [Nodes.Sensor(id: 1, node: 2, name: tr("Kho lạnh"), kind: "number", address: "192.168.8.40", path: "/rpc/Shelly.GetStatus", field: "temperature:0.tC", unit: "°C", low: 1, high: 8, state: "high", value: 9.2, at: DemoHome.ago(0)),
                           Nodes.Sensor(id: 2, node: 0, name: tr("Máy in"), address: "192.168.1.60", state: "ok", at: DemoHome.ago(0)),
                           Nodes.Sensor(id: 3, node: 0, name: tr("Cửa chính"), kind: "device", address: "z1", field: "contact", measures: "contact", high: 0.5, state: "high", value: 1, at: DemoHome.ago(0))]
    private static let own = ProcessInfo.processInfo.environment["OWN"] != nil // Zigbee by the app's own driver, for the tests
    private static let sticks: [Gateway.Zigbee.Stick] = own ? [.init(port: "usb-1", name: "USB Serial", adapter: ""), .init(port: "usb-2", name: "TI CC2652 USB", adapter: "zstack")] : [.init(port: "usb-1", name: "Sonoff Zigbee 3.0 USB Dongle Plus", adapter: "ember")]
    private var gates = [Gateway(node: 0, on: true, online: true, user: "buddy", port: 1883, problem: "", listening: true, busy: false, address: "192.168.1.10", things: [
        .init(id: "z1", name: tr("Cửa chính"), model: "Aqara MCCGQ11LM", online: true, points: [.init(id: "contact", measures: "contact", unit: "", value: 1, switch: false)]),
        .init(id: "z2", name: tr("Phòng ngủ"), model: "Sonoff SNZB-02D", online: true, points: [.init(id: "battery", measures: "battery", unit: "%", value: 86, switch: false), .init(id: "temperature", measures: "temperature", unit: "°C", value: 27.4, switch: false), .init(id: "humidity", measures: "humidity", unit: "%", value: 61, switch: false)]),
        .init(id: "s1", name: tr("Ổ cắm quạt"), model: "Shelly Plug S", online: true, points: [.init(id: "switch:0", measures: "onOff", unit: "", value: 0, switch: true), .init(id: "power", measures: "power", unit: "W", value: 0, switch: false)]),
    ], zigbee: .init(sticks: DemoHome.sticks, ready: true, on: false, port: "", adapter: "", phase: "", problem: "", until: 0, meeting: false, failed: false, own: DemoHome.own)), Gateway(node: 1, on: false, online: false, user: "buddy", port: 1883, problem: "", listening: false, busy: false, address: "", things: []), Gateway(node: 2, on: false, online: true, user: "buddy", port: 1883, problem: "", listening: false, busy: false, address: "192.168.8.2", things: [])]
    private var byItself = true
    private var second = SecondHub.News(possible: true, state: "ready", machine: "192.168.1.10", at: "192.168.1.11", host: "buddy-2", percent: 100, seen: DemoHome.ago(0))
    private var behind: Set = [2] // homes whose spoke has an older version
    private var oldSystem: Set = [2]
    private var slowFinder: Set = [2] // homes whose spoke failed to find people, until "Thử lại"
    private var outside = Channels(channels: [.init(kind: "email", on: true, target: "nha@example.com", sentAt: DemoHome.ago(95), error: ""), .init(kind: "teams", on: false, target: "", sentAt: 0, error: ""),
                                              .init(kind: "discord", on: false, target: "", sentAt: 0, error: "")],
                                   mail: .init(source: "app", server: "smtp.example.com:587", user: "nha@example.com", from: "nha@example.com"))
    private var search: Lookback?
    private var options: [String: [CameraOption]] = [:]
    private var people = People(ready: true, on: true, off: [], failed: false, tookMs: 640, leftOut: 0, groups: [
        .init(id: 1, subjectId: 0, name: "", face: false, clear: true, count: 4, at: DemoHome.ago(12), cameras: ["gate"], pictures: [1], sure: false),
        .init(id: 2, subjectId: 1, name: tr("Ba"), face: true, clear: true, count: 2, at: DemoHome.ago(35), cameras: ["yard", "gate"], pictures: [2], sure: false, percent: 90),
        .init(id: 3, subjectId: 0, name: "", face: false, clear: false, count: 1, at: DemoHome.ago(80), cameras: ["yard"], pictures: [3], sure: false, maybeId: 1, maybe: tr("Ba")),
    ], weeks: [(5, 9), (0, 0), (9, 13), (12, 16), (13, 17), (16, 20), (16, 20), (20, 22)].enumerated().map { .init(at: DemoHome.ago((8 - $0.offset) * 10_080), right: $0.element.0, all: $0.element.1) }, needed: 0)
    private static let notes: [ServerUpdate.Notes] = [
        .init(version: "1.17.0", date: ago(300), title: tr("Xem nhiều camera cùng lúc"), new: [tr("Cửa sổ nổi luôn nằm trên ứng dụng khác, tới 2 camera.")]),
        .init(version: "1.16.0", date: ago(3000), title: tr("Ghi chú phát hành"), new: [tr("Đọc ghi chú để biết bản mới có gì. Bấm vào một số để xem bản đó.")]),
        .init(version: "1.15.0", date: ago(6000), title: tr("Thời tiết hôm nay"), new: [tr("Nhắc cất đồ khi mưa, và cho biết chỗ nào thường có nắng lúc nào.")]),
    ]
    private static let noImou = Imou(connected: false, appId: "", events: "", error: "", cameras: [])
    private var imou = DemoHome.noImou
    private let started = Date()

    private var upgrades: [Upgrade] = []
    private var updating: Date?
    private var backups = (0 ..< 5).map { Backups.Saved(name: "night-\($0).bvbackup", kind: "night", at: DemoHome.ago(600 + $0 * 1440), size: 4_800_000 - $0 * 90_000) }
    private var ways = [SignInWay(id: "google", name: "Google", source: "server", clientId: "123-mau.apps.googleusercontent.com", tenant: "", redirect: "https://nha.example/auth/google/callback", spare: true),
                        SignInWay(id: "entra", name: "Microsoft", source: "", clientId: "", tenant: "", redirect: "https://nha.example/auth/entra/callback", spare: false)]
    private var xiaomi = Xiaomi(possible: true, accounts: [])

    /// A stream for the tests to play. Without it the demo cameras show still pictures.
    private var chips: [ChipView.Chip] = (ProcessInfo.processInfo.environment["CHIP"] == nil ? [] : [.init(state: "failed", problem: tr("Không còn thấy chip. Hãy tắt máy chủ, cắm chặt lại chip rồi bật lên."), tookMs: 240), .init(state: "starting")]) + [.init(state: "works", tookMs: 20)]
    let labelPhotos = (ProcessInfo.processInfo.environment["LABELS"] ?? "").split(separator: ",").compactMap { Data(base64Encoded: String($0)) } // photos, for the tests
    let clip = ProcessInfo.processInfo.environment["NOW"].flatMap { Data(base64Encoded: $0) }

    /// Sends a clip the way the server does: what has passed since the last whole picture at once, the rest piece by piece over ten seconds.
    nonisolated static func stream(_ clip: Data) -> AsyncThrowingStream<Data, Error> {
        AsyncThrowingStream { to in
            let sending = Task {
                let size = clip.count / 100
                for part in 0 ..< 100 {
                    to.yield(Data(clip[part * size ..< (part == 99 ? clip.count : (part + 1) * size)]))
                    if part > 10 { try await Task.sleep(for: .milliseconds(100)) }
                }
                to.finish()
            }
            to.onTermination = { _ in sending.cancel() }
        }
    }

    init() {
        if ProcessInfo.processInfo.arguments.contains("-dark") { layout.theme = "dark" }
        users = [user, User(id: 2, provider: "entra", principal: "8f14e45f-ceea-467f-a1d2-1c3b5a7e9f00", role: .operate, name: "An", protected: false, access: Access(limited: true, places: [5], cameras: [])),
                 User(id: 3, provider: "google", principal: "ba@example.com", role: .viewer, name: tr("Bà"), protected: false, access: Access())]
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
        if let room = ProcessInfo.processInfo.environment["SCAN"].flatMap({ Data(base64Encoded: $0) }) { // for the tests
            scans[1] = room
            (map.surfaces, map.scans) = ([], [.init(id: 1, name: tr("Tầng 1"), x: 4.5, min: [-4.5, 0, -3], max: [4.5, 2.6, 3], cut: 1.6)])
        }
        if clip != nil { map = HouseMap() } // the same test sees a home without a map
        for camera in cameras { options[camera.id] = Self.options(for: camera.id) }
        if ProcessInfo.processInfo.environment["DIM"] != nil { // a lamp that dims, a curtain, and a motor still to add, for the tests
            gadgets += [Gadget(id: 2, name: tr("Đèn phòng khách"), kind: "light", cameraId: "", option: "l1", on: "on", off: "off", isOn: false, offAt: 0, switchedAt: 0, problem: "", node: 0, device: "d1", level: 60, dims: true),
                        Gadget(id: 3, name: tr("Rèm khách"), kind: "curtain", cameraId: "", option: "position", on: "on", off: "off", isOn: false, offAt: 0, switchedAt: 0, problem: "", node: 0, device: "c1", level: 40, stops: true)]
            gates[0].things.append(.init(id: "m1", name: tr("Rèm phòng ngủ"), model: "Tuya TS130F", online: true, points: [.init(id: "position", measures: "position", unit: "%", value: 100, switch: false, ask: true)]))
        }
    }

    private static func box(_ kind: String, _ width: Float, _ height: Float, _ depth: Float, x: Float, z: Float, y: Float? = nil, turned: Bool = false) -> HouseMap.Surface {
        let axes: [Float] = turned ? [0, 0, -1, 0, 0, 1, 0, 0, 1, 0, 0, 0] : [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0]
        return .init(kind: kind, size: [width, height, depth], transform: axes + [x, y ?? height / 2, z, 1])
    }

    private static func ago(_ minutes: Int) -> Int { Int(Date().timeIntervalSince1970) - minutes * 60 }

    private struct Fields: Decodable {
        var did, clientId, tenant, id, value, text, cameraId, name, url, username, provider, principal, model, target, server, user, from, what: String?
        var on, stop: Bool?
        var role: Role?
        var everyMinutes, placeId, subjectId, level: Int?
        var password: String?
        var new: Bool?
    }

    func answer(_ method: String, _ path: String, _ body: Data?) throws -> Data {
        let parts = path.split(separator: "?")[0].split(separator: "/").dropFirst().map(String.init) // without "api"
        let fields = body.flatMap { try? JSONDecoder().decode(Fields.self, from: $0) }
        func json(_ value: some Encodable) throws -> Data { try JSONEncoder().encode(value) }
        let id = parts.count > 1 ? parts[1] : ""

        if method == "POST", parts.first == "ask" || parts.last == "lookback", user.aiAllowed != true {
            throw APIError(code: "ai_consent", message: tr("Để làm việc này, máy chủ của bạn gửi hình từ camera và câu hỏi tới Anthropic (Claude). Trong hình có thể có người trong nhà. Bạn đổi ý lúc nào cũng được trong Cài đặt. Nhà mẫu không gửi gì đi."))
        }
        switch (method, parts.first, parts.count > 2 ? parts[2] : nil) {
        case ("PUT", "ai-consent", _): user.aiAllowed = body.flatMap { try? JSONDecoder().decode([String: Bool].self, from: $0) }?["allowed"]
        case ("GET", "chip", _):
            defer { if chips.count > 1, chips[0].state != "failed" { chips.removeFirst() } } // each look finds it a step further
            return try json(chips[0])
        case ("POST", "chip", _): if chips.count > 1 { chips.removeFirst() }
        case ("GET", "ai", _): return try json(["model": model, "source": "app", "ending": "MAU"])
        case ("GET", "channels", _): return try json(outside)
        case (_, "channels", _): // nothing is sent from the demo home
            guard let i = outside.channels.firstIndex(where: { $0.kind == id }) else { break }
            if method == "DELETE" { outside.channels[i] = .init(kind: id, on: false, target: "", sentAt: 0, error: "") } else {
                if let target = fields?.target, !target.isEmpty { outside.channels[i].target = target }
                if let on = fields?.on { outside.channels[i].on = on }
                if method == "POST" || fields?.target?.isEmpty == false { outside.channels[i].sentAt = Self.ago(0) }
            }
        case (_, "mail", _): outside.mail = .init(source: method == "PUT" ? "app" : "", server: fields?.server ?? "", user: fields?.user ?? "", from: fields?.from ?? "")
        case ("GET", "presence", _):
            return try json([Presence(userId: 1, name: user.name, devices: 2, active: true, lastSeen: Self.ago(0), watching: []),
                             Presence(userId: 2, name: "An", devices: 1, active: true, lastSeen: Self.ago(0), watching: [.init(cameraName: tr("Cổng"), recording: false)])])
        case ("GET", "activity", _):
            func item(_ id: Int, _ name: String, _ kind: String, _ text: String, _ about: String, _ minutes: Int, _ long: Int = 0) -> Activity {
                Activity(id: id, name: name, kind: kind, text: text, about: about, at: Self.ago(minutes), endedAt: Self.ago(minutes - long))
            }
            let all = [item(5, "An", "watch", tr("Xem camera"), tr("Cổng"), 4, 4), item(4, "An", "signin", tr("Đăng nhập"), "Google, iPhone", 6),
                       item(3, user.name, "change", tr("Đổi vai trò"), "An", 95), item(2, user.name, "replay", tr("Xem bản ghi"), tr("Sân sau"), 1500, 12),
                       item(1, user.name, "signin", tr("Đăng nhập"), "Google, Mac", 1520)]
            let asked = path.contains("user=2") ? "An" : path.contains("user=1") ? user.name : nil
            return try json(all.filter { asked == nil || $0.name == asked })
        case ("GET", "monitor", _):
            let week = path.contains("days=7"), until = Self.ago(0), step = (week ? 7 * 86400 : 86400) / 96
            func row(_ id: String, _ host: String, _ state: String, _ reasons: [String], _ rate: Double, snmp: Bool = false) -> Monitor.Row {
                let points = (0 ..< 96).filter { $0 != 40 }.map { i in
                    let wave = 1 + 0.25 * sin(Double(i) / 7), up = state == "trouble" && (60 ..< 63).contains(i) ? 0 : 1.0
                    return Monitor.Point(at: until - (96 - i) * step, up: up, answer: up == 0 ? nil : 6 * wave, video: up == 0 ? nil : rate * wave, sent: snmp && up > 0 ? rate * wave * 1.2 : nil, received: snmp && up > 0 ? rate * 0.1 : nil)
                }
                return Monitor.Row(id: id, name: cameras.first { $0.id == id }?.name ?? id, host: host, state: state, reasons: reasons, bridged: false, checked: until, answer: 6, up: state == "trouble" ? 0.968 : 1, video: rate,
                                   sent: snmp ? rate * 1.2 : nil, received: snmp ? rate * 0.1 : nil, source: snmp ? "snmp" : "", snmp: snmp ? .init(username: "buddy", uptime: 9 * 86400) : nil, points: points,
                                   destinations: snmp ? [.init(country: "VN", abroad: false, sent: 2.1e6, received: 3e5, addresses: 1, top: [.init(ip: "203.0.113.9", sent: 2.1e6, received: 3e5, last: until - 60)]),
                                                         .init(country: "SG", abroad: true, sent: 6.4e5, received: 9e4, addresses: 1, top: [.init(ip: "198.51.100.7", sent: 6.4e5, received: 9e4, last: until - 900)])] : [], tracked: true)
            }
            return try json(Monitor(from: until - 96 * step, until: until, cameras: [row("gate", "192.168.1.21", "good", [], 3.8e6, snmp: true), row("yard", "192.168.1.22", "trouble", [tr("Hay mất kết nối")], 2.1e6), row("living", "192.168.1.23", "good", [], 1.4e6)], flows: Flows(address: "192.168.1.1", country: "VN", last: until, hours: 24)))
        case (_, "cameras", "snmp"): break
        case ("POST", "cameras", nil) where id == "label": // the last digit of the serial number says how it goes
            func say(_ state: String, _ message: String, ask: Bool = false) throws -> Data { try json(LabelSections.Answer(state: state, message: message, name: state == "unknown" ? "" : "Imou C22EP", url: "http://192.168.1.40/", ask: ask, choices: [])) }
            let text = fields?.text ?? "", sent = fields?.url?.isEmpty == false
            if !sent, text.contains("DEMO0002") { return try say("new", tr("Camera này chưa có mật khẩu. Buddy Vision sẽ đặt mã an toàn trên tem làm mật khẩu.")) }
            if !sent, text.contains("DEMO0003") { return try say("password", tr("Mã trên tem không còn đúng, vì mật khẩu đã được đổi. Hãy nhập mật khẩu thiết bị bạn đã đặt trong app của hãng."), ask: true) }
            if !text.contains("DEMO") { return try say("unknown", tr("Mã này không phải mã trên tem của Imou, Ezviz, Dahua hay Hikvision. Tem Tapo không có mật khẩu camera, hãy xem Hướng dẫn theo hãng.")) }
            return try say("added", tr("Đã thêm. Camera kết nối thẳng trong mạng nhà."))
        case ("GET", "diagnosis", _): return Data(#"{"on":\#(linked),"createdAt":\#(Self.ago(3000)),"expiresAt":\#(Self.ago(-43200)),"usedAt":\#(Self.ago(12))}"#.utf8)
        case ("DELETE", "diagnosis", _): linked = false
        case ("GET", "homes", _):
            return try json(Homes(homes: [.init(id: 0, name: "", online: true, waiting: false, lastSeen: 0, cameras: cameras.map(\.id), own: false)]
                + spokes.map { .init(id: $0.id, name: $0.name, online: $0.online, waiting: $0.joinedAt == 0, lastSeen: $0.lastSeen, cameras: [], rules: ownRules ?? rules, own: ownRules != nil, locked: $0.locked) }, rules: rules))
        case (_, "homes", _): // the common rules, or those of the one other home
            let new = body.flatMap { try? JSONDecoder().decode(Homes.Rules.self, from: $0) }
            if id == "rules" { rules = new ?? rules } else { ownRules = new }
        case ("GET", "gadgets", _) where id == "found": return try json(GadgetsView.Search(found: gadgets.count > 1 ? [] : [siren], silent: []))
        case ("GET", "gadgets", _): return try json(gadgets)
        case ("POST", "gadgets", "switch"):
            guard let i = gadgets.firstIndex(where: { String($0.id) == id }) else { break }
            var one = gadgets[i]
            if one.kind == "curtain" {
                one.level = fields?.stop == true ? 50 : Double(fields?.level ?? (fields?.on == true ? 100 : 0)) // stopped half way
            } else {
                one.isOn = fields?.on == true
                if let level = fields?.level { one.level = Double(level) }
            }
            one.switchedAt = Self.ago(0)
            gadgets[i] = one
        case ("DELETE", "gadgets", _): gadgets.removeAll { String($0.id) == id }
        case (_, "gadgets", _):
            guard let body, var gadget = try? JSONDecoder().decode(Gadget.self, from: body) else { break }
            if gadget.id == 0, gadget.kind == "curtain", gadget.sure != true { throw APIError(code: "invalid", message: tr("Hãy xác nhận đây là rèm, không phải cửa hay cổng.")) } // the motor doesn't say what it moves
            if let i = gadgets.firstIndex(where: { $0.id == gadget.id }) { gadgets[i] = gadget } else {
                gadget.id = (gadgets.map(\.id).max() ?? 0) + 1
                gadgets.append(gadget)
            }
        case ("GET", "rhythm", _):
            func now(_ name: String) -> Rhythm.Now { .init(name: name, state: "started", usual: "06:10", at: Int(Calendar.current.startOfDay(for: Date()).timeIntervalSince1970) + 6 * 3600 + 720, days: 7, needs: 7) }
            return try json(Rhythm(mine: rhythm, now: rhythm == nil ? nil : now(user.name), people: users.dropFirst().map { .init(id: $0.id, name: $0.name) }, shared: [now(tr("Mẹ"))]))
        case ("GET", "children", _):
            for i in kids.indices { // the first camera keeps seeing the child
                if kids[i].last?.id == 4 { kids[i].last?.until = Self.ago(0); kids[i].path?[0].until = Self.ago(0) }
            }
            for i in kids.indices {
                kids[i].home = flows.filter { $0.enabled && $0.when?.kind == "arrival" }.map { .init(id: $0.id, name: $0.name, from: $0.when?.from ?? "", to: $0.when?.to ?? "", days: $0.when?.days ?? [], skips: $0.skips, today: "", state: "") }
            }
            return try json(Children(children: kids, adults: subjects.filter { $0.kind == "person" && $0.id != 40 }.map { .init(id: $0.id, name: $0.name, today: $0.id == 1) }, looks: 212, maxLooks: 1500))
        case ("DELETE", "children", _): kids.removeAll { String($0.id) == id }
        case (_, "children", _):
            guard let body, var kid = try? JSONDecoder().decode(Child.self, from: body) else { break }
            if let i = kids.firstIndex(where: { $0.id == kid.id }) { kids[i] = kid } else {
                kid.id = 41 + kids.count
                kids.append(kid)
            }
        case ("GET", "menu", _): return try json(flows.filter(\.menu).map { Flow.Pinned(id: $0.id, name: $0.name, kind: $0.when?.kind ?? "", enabled: $0.enabled, problem: "", skips: $0.skips, maySkip: true, runs: $0.lastAt > 0 ? [.init(at: $0.lastAt, about: tr("Sân trước"), failed: "", test: false)] : []) })
        case ("GET", "capabilities", _): return try json(cameras.map(able))
        case ("GET", "automations", "runs"): return try json(flows.filter { String($0.id) == id && $0.lastAt > 0 }.map { Flow.Run(at: $0.lastAt, about: $0.when?.kind == "arrival" ? tr("Chưa chắc Bi đã về: có người ở Cổng, app chưa nhận ra là ai") : tr("Sân trước"), failed: "", test: false, late: $0.alone) })
        case ("GET", "automations", "seen"):
            let seen = people.groups.filter { $0.cameras.contains("gate") }
            return try json(Flow.Day(from: Self.ago(150), to: Self.ago(0), children: [.init(id: 40, name: tr("Bi"))], cameras: [
                .init(cameraId: "gate", events: 3, people: seen.count, faces: seen.count, child: seen.count { $0.subjectId == 40 }, groups: seen.map(\.id))]))
        case ("GET", "automations", _): return try json(Flow.Shelf(automations: flows, templates: shelf, ai: true, unwatched: ["yard"], sensors: sensors, spots: spots))
        case ("PUT", "automations", "skips"):
            guard let i = flows.firstIndex(where: { String($0.id) == id }), let body else { break }
            flows[i].skips = try JSONDecoder().decode([Skip].self, from: body)
            for n in flows[i].skips.indices { flows[i].skips[n].by = flows[i].skips[n].by ?? user.name }
            return try json(flows[i].skips)
        case ("POST", "automations", "run"): return try json(Flow.Done(done: flows.first { String($0.id) == id }?.thens.map { .init(kind: $0.kind, failed: "") } ?? []))
        case ("POST", "automations", _) where id == "try":
            let seen = events.prefix(3).map { Flow.Trial.Time(at: $0.at, camera: $0.cameraName, text: "", event: $0) }
            return try json(Flow.Trial(total: seen.count, times: Array(seen), note: ""))
        case ("POST", "automations", _) where id == "draft":
            return try json(Flow.Draft(automation: Flow(name: tr("Có người ngoài cổng ban đêm"), when: .init(kind: "seen", cameras: ["gate"], sees: ["person"]), ifs: [.init(kind: "hours", from: "22:00", to: "06:00")], thens: [.init(kind: "switch", gadget: 1, seconds: 300), .init(kind: "notify")]), notes: []))
        case ("DELETE", "automations", _): flows.removeAll { String($0.id) == id }
        case (_, "automations", _):
            guard let body, var flow = try? JSONDecoder().decode(Flow.self, from: body) else { break }
            if let i = flows.firstIndex(where: { $0.id == flow.id }) { flow.skips = flows[i].skips; flows[i] = flow } else {
                flow.id = (flows.map(\.id).max() ?? 0) + 1
                flows.append(flow)
            }
            return try json(["id": flow.id])
        case ("GET", "counter", _): return try json(counter)
        case ("POST", "counter", "done"): counter.cards.removeAll { String($0.id) == id }
        case ("POST", "counter", _):
            struct Who: Decodable { var id: Int; var code: String }
            let who = body.flatMap { try? JSONDecoder().decode(Who.self, from: $0) }
            guard let one = counter.customers.first(where: { $0.code == who?.code || $0.id == who?.id }) else { throw APIError(code: "invalid", message: tr("Không có khách nào dùng mã này. Hãy hỏi lại khách.")) }
            counter.cards.append(.init(id: (counter.cards.map(\.id).max() ?? 0) + 1, flow: tr("Khách quen tới quầy"), text: "\(one.name): \(one.note)", guess: false, at: Self.ago(0)))
        case (_, "customers", "faces"):
            guard let i = counter.customers.firstIndex(where: { String($0.id) == id }) else { break }
            counter.customers[i].faces = method == "DELETE" ? 0 : min((counter.customers[i].faces ?? 0) + 1, 5)
            return try json(["faces": counter.customers[i].faces ?? 0])
        case ("DELETE", "customers", _): counter.customers.removeAll { String($0.id) == id }
        case (_, "customers", _):
            guard let body, var one = try? JSONDecoder().decode(Counter.Customer.self, from: body) else { break }
            if let i = counter.customers.firstIndex(where: { $0.id == one.id }) { counter.customers[i] = one } else {
                (one.id, one.code) = ((counter.customers.map(\.id).max() ?? 0) + 1, "731904")
                counter.customers.append(one)
            }
            return try json(one)
        case ("GET", "people", "pictures"): return picture("", of: parts.last == "2" ? "yard" : "gate")
        case ("GET", "people", _): return try json(people)
        case (_, "people", _):
            struct Wish: Decodable { var on: Bool?; var off: [String]?; var subjectId: Int? }
            let wish = body.flatMap { try? JSONDecoder().decode(Wish.self, from: $0) }
            if let i = people.groups.firstIndex(where: { String($0.id) == id }) {
                if method == "DELETE" { people.groups.remove(at: i) } else {
                    let subject = wish?.subjectId ?? 0
                    (people.groups[i].subjectId, people.groups[i].name, people.groups[i].sure) = (subject, subjects.first { $0.id == subject }?.name ?? "", subject > 0)
                    people.groups[i].maybeId = nil
                }
            } else { (people.on, people.off) = (wish?.on ?? people.on, wish?.off ?? people.off) }
        case (_, "subjects", "faces"):
            guard let i = subjects.firstIndex(where: { String($0.id) == id }) else { break }
            let query = items(of: path)
            if method == "POST", query["agreed"] != nil, query["other"] == nil { throw APIError(code: "looks_like", message: tr("Khuôn mặt này rất giống Mẹ.")) }
            subjects[i].faces = method == "DELETE" ? 0 : min((subjects[i].faces ?? 0) + 1, 5)
            subjects[i].faceSeen = subjects[i].faces == 0 ? [1, 2] : []
            return try json(["faces": subjects[i].faces ?? 0])
        case (_, "subjects", "me"):
            guard let i = subjects.firstIndex(where: { String($0.id) == id }) else { break }
            subjects[i].adminId = method == "DELETE" ? 0 : user.id
            subjects[i].meByClothes = body.flatMap { try? JSONDecoder().decode([String: Bool].self, from: $0) }?["meByClothes"]
        case ("GET", "sightings", "picture"):
            let one = kids.lazy.flatMap { $0.path ?? [] }.first { String($0.id) == id }
            return picture(one?.cameraName ?? "", of: one?.cameraId ?? "")
        case (_, "sightings", _):
            for i in kids.indices {
                guard let at = kids[i].path?.firstIndex(where: { String($0.id) == id }) else { continue }
                if fields?.what == "mistake" { kids[i].path?.remove(at: at); kids[i].last = kids[i].path?.first } else if fields?.what == "child" { kids[i].path?[at].sure = true } else if let who = subjects.first(where: { $0.id == fields?.subjectId }) {
                    kids[i].path?[at].with = "known"
                    kids[i].path?[at].adult = who.name
                    alerts.removeAll { $0.aboutChild }
                }
            }
        case (_, "rhythm", _): rhythm = body.flatMap { try? JSONDecoder().decode(Rhythm.Choice.self, from: $0) }
        case ("GET", "second", _): return try json(second)
        case ("DELETE", "second", _):
            second = .init(possible: true, state: "none", machine: second.machine, at: "", host: "", percent: 0, seen: 0)
            return try json(second)
        case ("POST", "second", _): (second.machine, second.at) = (second.at, second.machine)
        case ("GET", "nodes", "devices"):
            return try json([Nodes.Device(address: "192.168.1.40", mac: "", maker: "Shelly", camera: ""), .init(address: "192.168.1.60", mac: "", maker: "Brother", camera: ""), .init(address: "192.168.1.61", mac: "", maker: "", camera: "", modbus: true)])
        case ("GET", "nodes", "history"):
            let until = Self.ago(0), step = (path.contains("days=7") ? 7 * 86400 : 86400) / 96, here = sensors.filter { String($0.node) == id && $0.kind == "number" }
            func wave(_ i: Int, _ middle: Double, _ swing: Double) -> Double { middle + swing * sin(Double(i) / 7) }
            let points = (0 ..< 96).filter { $0 != 40 }.map { i -> Nodes.Past.Point in
                .init(at: until - (96 - i) * step, cpu: wave(i, 18, 9), memory: wave(i, 41, 2), temperature: wave(i, 52, 4), delay: id == "0" ? nil : wave(i, 38, 8), traffic: id == "0" ? nil : wave(i, 2.4e6, 4e5))
            }
            let readings = (0 ..< 96).map { i -> Nodes.Past.Reading in .init(at: until - (96 - i) * step, value: wave(i, 5, 4.2)) }
            return try json(Nodes.Past(from: until - 96 * step, until: until, points: points, sensors: Dictionary(uniqueKeysWithValues: here.map { ("\($0.id)", readings) })))
        case ("POST", "nodes", "numbers"):
            let place = body.flatMap { try? JSONDecoder().decode([String: String].self, from: $0) }?["path"] ?? ""
            if place.contains("/holding/") || place.contains("/40") { return try json([Nodes.Number(path: "modbus:1", field: "holding/100/u16", value: 2301), .init(path: "modbus:1", field: "holding/100/i16", value: 2301), .init(path: "modbus:1", field: "holding/100/u32", value: 150_798_336)]) }
            if place.hasPrefix("modbus:") { return try json([Nodes.Number(path: "modbus:1", field: "input/12/f32", value: 735, measures: "power", unit: "W"), .init(path: "modbus:1", field: "input/342/f32", value: 42, measures: "energy", unit: "kWh"), .init(path: "modbus:1", field: "input/2/f32", value: 229.8, measures: "voltage2", unit: "V")]) }
            return try json([Nodes.Number(path: "/rpc/Shelly.GetStatus", field: "wifi.rssi", value: -58), .init(path: "/rpc/Shelly.GetStatus", field: "temperature:0.tC", value: 4.2)])
        case ("POST", "nodes", "system"): oldSystem.remove(Int(id) ?? 0)
        case ("POST", "nodes", "update"): behind.remove(Int(id) ?? 0)
        case ("POST", "nodes", "finder"): slowFinder.remove(Int(id) ?? 0)
        case ("GET", "gateways", _): return try json(gates)
        case ("GET", "nodes", "gateway"): return try json([Gateway.Joinable(address: "192.168.1.71", name: "Shelly Plug", make: "Shelly", state: "free", server: ""), .init(address: "192.168.1.72", name: "Tasmota", make: "Tasmota", state: "elsewhere", server: "192.168.1.5")])
        case ("PUT", "nodes", "gateway"):
            let wish = body.flatMap { try? JSONDecoder().decode([String: Bool].self, from: $0) }, first = gates.first { String($0.node) == id }?.listening == false
            if let i = gates.firstIndex(where: { String($0.node) == id }) { (gates[i].on, gates[i].listening) = (wish?["on"] == true, gates[i].listening || wish?["on"] == true) }
            return try json(["password": first || wish?["renew"] == true ? "mau-mat-khau-moi" : ""])
        case ("POST", "nodes", "gateway"): break
        case ("POST", "nodes", "matter") where path.contains("/remove"):
            guard let body, body.range(of: Data(#""lost":true"#.utf8)) != nil else { throw APIError(code: "matter_away", message: tr("Thiết bị không trả lời nên chưa gỡ được.")) } // there is none to answer
            for i in gates.indices { gates[i].things.removeAll { $0.matter } }
        case ("POST", "nodes", "matter"):
            guard let i = gates.firstIndex(where: { String($0.node) == id }), !gates[i].things.contains(where: \.matter) else { throw APIError(code: "matter", message: tr("Thiết bị này đã có trong app rồi.")) }
            gates[i].things += [.init(id: "matter/a1", name: "Hue Bridge", model: "Philips Hue Bridge", online: true, points: [], paired: true),
                                .init(id: "matter/a1/3", name: tr("Đèn hành lang"), model: "Hue White", online: true, points: [.init(id: "3/onOff", measures: "onOff", unit: "", value: 1, switch: true)])]
        case ("PUT", "zigbee", _):
            struct Wish: Decodable { var on: Bool; var adapter: String? }
            guard let wish = body.flatMap({ try? JSONDecoder().decode(Wish.self, from: $0) }) else { break }
            let on = wish.on
            if id == "pairing" {
                gates[0].zigbee?.until = on ? Date.now.timeIntervalSince1970 + 254 : 0
                if on { gates[0].things.append(.init(id: "z3", name: tr("Cảm biến cửa"), model: "Ikea E2013", online: true, points: [.init(id: "contact", measures: "contact", unit: "", value: 0, switch: false)], paired: true)) }
            } else {
                if Self.own { // a device that doesn't report until "Thử lại", which is a second "on"
                    if on, wish.adapter != "ember" { throw APIError(code: "zigbee", message: tr("Hiện chỉ dùng được USB Zigbee chip Silicon Labs.")) }
                    if on { gates[0].zigbee?.adapter = "ember" }
                    let again = gates[0].zigbee?.on == true
                    gates[0].zigbee?.warning = on && !again ? tr("Có thiết bị chưa chịu gửi số liệu. Hãy đánh thức thiết bị rồi bấm Thử lại.") : nil
                    if on && !again { gates[0].things.append(.init(id: "z4", name: tr("Còi báo động"), model: "Heiman HS2WD", online: true, points: [.init(id: "alarm", measures: "onOff", unit: "", value: 0, switch: true), .init(id: "level", measures: "level", unit: "%", value: 50, switch: false)], paired: true)) }
                }
                gates[0].zigbee?.on = on
                gates[0].zigbee?.port = "usb-1"
                gates[0].zigbee?.phase = on ? "running" : ""
                for i in gates[0].things.indices where gates[0].things[i].id.hasPrefix("z") { gates[0].things[i].paired = on }
            }
        case ("POST", "zigbee", _):
            let gone = body.flatMap { try? JSONDecoder().decode([String: String].self, from: $0) }?["device"]
            gates[0].things.removeAll { $0.id == gone }
        case ("GET", "nodes", _):
            func node(_ s: Spoke) -> Nodes.Node {
                let state = s.joinedAt == 0 ? "waiting" : s.locked ? "locked" : s.online ? "good" : "lost"
                let finder: Nodes.Finder? = s.id == 0 || !s.online ? nil : slowFinder.contains(s.id) ? .init(state: "failed", why: "slow") : .init(state: "ready", seconds: 0.9)
                return .init(id: s.id, name: s.name, online: s.online, host: s.host, networks: s.networks, cameras: s.cameras, joinedAt: s.joinedAt, lastSeen: s.lastSeen, card: s.card, state: state, reasons: [],
                      health: s.online ? .init(cpu: 14, memory: 38, disk: 27, temperature: 51, uptime: 19 * 86400) : nil, delay: s.online && s.id > 0 ? 38 : nil, traffic: s.online && s.id > 0 ? 2.4e6 : nil, checked: Self.ago(0),
                      version: s.joinedAt == 0 ? "" : behind.contains(s.id) ? "waiting" : "current", failure: "", system: s.id == 0 ? nil : .init(built: Self.ago(60 * 24 * 40), version: oldSystem.contains(s.id) ? "waiting" : "current", failure: ""), alone: s.id == 0 || !s.online ? nil : rules.keep ? .init(cameras: 2, flows: 1) : .init(cameras: 0, flows: 0), finder: finder, setup: s.online ? "given" : "waiting", setupAt: s.online ? Self.ago(130) : 0, lockedAt: s.lockedAt)
            }
            return try json(Nodes(nodes: [node(Spoke(id: 0, name: "", online: true, host: "buddy", networks: ["192.168.1.0/24"], cameras: cameras.count, joinedAt: 1, lastSeen: Self.ago(0), link: "", card: true))] + spokes.map(node), sensors: sensors, byItself: byItself))
        case (_, "nodes", _): byItself = (body.flatMap { try? JSONDecoder().decode([String: Bool].self, from: $0) })?["byItself"] ?? byItself
        case ("DELETE", "sensors", _): sensors.removeAll { String($0.id) == id }
        case (_, "sensors", _):
            guard let body, var one = try? JSONDecoder().decode(Nodes.Sensor.self, from: body) else { break }
            if let i = sensors.firstIndex(where: { $0.id == one.id }) { sensors[i] = one } else {
                (one.id, one.state, one.value, one.at) = ((sensors.map(\.id).max() ?? 0) + 1, "ok", one.kind == "number" ? 4.2 : gates.flatMap(\.things).first { $0.id == one.address }?.points.first { $0.id == one.field }?.value, Self.ago(0))
                sensors.append(one)
            }
        case ("GET", "spokes", _): return try json(spokes)
        case (_, "spokes", "lock"): if let i = spokes.firstIndex(where: { String($0.id) == id }) { spokes[i].online = method != "POST"; spokes[i].lockedAt = method == "POST" ? Self.ago(0) : 0 }
        case ("DELETE", "spokes", _): spokes.removeAll { String($0.id) == id }
        case ("PUT", "spokes", _): if let i = spokes.firstIndex(where: { String($0.id) == id }) { spokes[i].name = fields?.name ?? spokes[i].name }
        case ("POST", "spokes", _): // a link that leads nowhere
            if id.isEmpty { spokes.append(Spoke(id: (spokes.map(\.id).max() ?? 0) + 1, name: fields?.name ?? "", online: false, host: "", cameras: 0, joinedAt: 0, lastSeen: 0, link: "", card: true)) }
            guard var made = id.isEmpty ? spokes.last : spokes.first(where: { String($0.id) == id }) else { break }
            made.link = "https://nha.example/spoke/MAU"
            return try json(made)
        case ("GET", "imou", _): return try json(imou)
        case (_, "imou", _):
            struct Wish: Decodable { var appId, deviceId, cameraId: String? }
            let wish = body.flatMap { try? JSONDecoder().decode(Wish.self, from: $0) }
            if method == "DELETE" { imou = Self.noImou } else if let app = wish?.appId {
                imou = Imou(connected: true, appId: app, events: "", error: "", cameras: [.init(deviceId: "1A2B3C", deviceName: "Ranger", cameraId: "living"), .init(deviceId: "4D5E6F", deviceName: "Bullet", cameraId: "")])
            } else if let i = imou.cameras.firstIndex(where: { $0.deviceId == wish?.deviceId }), let camera = wish?.cameraId { imou.cameras[i].cameraId = camera }
            return Data()
        case ("GET", "router", _): return Data(#"{"router":null}"#.utf8)
        case ("GET", "flows", _): return Data(#"{"flows":null,"collector":"192.168.1.10"}"#.utf8)
        case ("GET", "update", _):
            let t = updating.map { Date().timeIntervalSince($0) } ?? -1, done = t >= 16 // a short play of what a server does in minutes
            return try json(ServerUpdate(possible: true, installed: true, silent: false, phase: t < 0 ? "" : t < 3 ? "saving" : t < 11 ? "fetching" : done ? "done" : "restarting", progress: Int(min(max(t - 4, 0) * 14, 100)),
                                         reason: "", at: Int(Date().timeIntervalSince1970), running: Self.ago(3000), latest: Self.ago(300), checkedAt: Self.ago(2),
                                         changes: done ? [] : ["Show recordings within seconds, at their real time", "Keep what each camera can do, and scan again on request"],
                                         version: done ? "1.17.0" : "1.16.0", next: "1.17.0", news: done ? [] : [Self.notes[0]], releases: Array(Self.notes.dropFirst(done ? 0 : 1))))
        case ("POST", "update", _): if id.isEmpty { updating = .now }
        case ("GET", "backups", _) where parts.last == "files":
            return try json([Clouds.File(id: "1", home: "nha.example", mine: true, at: Self.ago(600), size: 4_800_000), Clouds.File(id: "2", home: "nha-cu.example", mine: false, at: Self.ago(9000), size: 4_100_000)])
        case ("GET", "backups", _) where id == "clouds": return try json(clouds)
        case ("PUT", "backups", _) where id == "clouds": clouds.password = true
        case ("DELETE", "backups", _) where id == "clouds": if let i = clouds.clouds.firstIndex(where: { $0.kind == parts.last }) { clouds.clouds[i].connected = false }
        case ("POST", "backups", _) where id == "clouds" && parts.last != "restore": // no real Google or Microsoft is asked from the demo home
            for i in clouds.clouds.indices {
                if clouds.clouds[i].kind == parts.dropFirst(2).first { (clouds.clouds[i].connected, clouds.clouds[i].account) = (true, "nha@example.com") } else if parts.count == 2, clouds.clouds[i].connected { clouds.clouds[i].sentAt = Self.ago(0) }
            }
        case ("GET", "backups", _): return try json(Backups(possible: true, failed: false, askCode: true, backups: backups, plan: plan))
        case ("PUT", "backups", _):
            if let body, let new = try? JSONDecoder().decode(Backups.Plan.self, from: body) { (plan, backups) = (new, Array(backups.prefix(new.keep))) }
        case ("POST", "backups", _):
            guard id.isEmpty else { throw APIError(code: "demo", message: tr("Nhà mẫu không có máy chủ thật nên không làm được việc này.")) }
            backups.insert(.init(name: "night-\(UUID().uuidString)", kind: "night", at: Self.ago(0), size: 4_900_000), at: 0)
        case ("GET", "signin", _): return try json(ways)
        case (_, "signin", _): // no real Google or Microsoft is asked from the demo home
            guard let i = ways.firstIndex(where: { $0.id == id }) else { break }
            (ways[i].source, ways[i].clientId, ways[i].tenant) = method == "DELETE" ? ("", "", "") : ("app", fields?.clientId ?? "", fields?.tenant ?? "")
        case ("GET", "problems", _):
            return Data(#"{"since":\#(Self.ago(3000)),"server":{"go":"demo"},"problems":[{"level":"ERROR","message":"alert not sent","details":"channel=discord","reason":"connection refused","count":2,"last":\#(Self.ago(95))},{"level":"WARN","message":"camera unreachable","details":"camera=yard","count":12,"last":\#(Self.ago(240))}]}"#.utf8)
        case ("GET", "xiaomi", _): return try json(xiaomi)
        case ("POST", "xiaomi", _):
            if id == "cameras" { if let i = xiaomi.accounts.first?.cameras.firstIndex(where: { $0.did == fields?.did }) { xiaomi.accounts[0].cameras[i].cameraId = "x\(i)" } } else if fields?.username != nil {
                return Data(#"{"step":"verify","sentTo":"0912***678"}"#.utf8)
            } else {
                xiaomi.accounts = [.init(id: "1234567890", failed: false, cameras: [.init(cameraId: "", did: "1", name: tr("Bếp"), model: "chuangmi.camera.v3", address: "192.168.1.41"), .init(cameraId: "", did: "2", name: tr("Hành lang"), model: "isa.camera.hlc7", address: "192.168.1.42")])]
                return Data(#"{"step":"done"}"#.utf8)
            }
        case ("DELETE", "xiaomi", _): xiaomi.accounts = []
        case ("GET", "firmware", _) where id == "upgrades": return try json(upgrades)
        case ("GET", "firmware", _):
            return try json([Firmware(cameraId: "gate", manufacturer: "Hikvision", model: "DS-2CD2143G2-I", firmware: "V5.7.15", hardware: "G2", state: upgrades.isEmpty ? "new" : "latest", latest: "V5.7.18", changes: tr("Sửa lỗi bảo mật và ổn định hơn khi mạng yếu."), checkedAt: Self.ago(200)),
                             Firmware(cameraId: "yard", manufacturer: "Dahua", model: "IPC-HFW2431S", firmware: "2.800.0000", state: "found", latest: "2.840.0000", upload: true, page: "https://www.dahuasecurity.com", checkedAt: Self.ago(200)),
                             Firmware(cameraId: "living", manufacturer: "TP-Link", model: "Tapo C210", firmware: "1.4.7", hardware: "2.0", state: "latest", checkedAt: Self.ago(200))])
        case (_, "cameras", "firmware"):
            upgrades = [Upgrade(cameraId: id, by: user.name, from: "V5.7.15", to: "V5.7.18", state: "done", percent: 100, message: "", startedAt: Self.ago(0), endedAt: Self.ago(0))]
        case ("POST", "cameras", "live"): return Data(#"{"path":"/","now":"/now","lightest":true}"#.utf8)
        case ("GET", "me", _): return try json(Passkeys(possible: true, passkeys: passkeys))
        case ("DELETE", "me", _): passkeys.removeAll { $0.id == parts.last }
        case ("PUT", "ai", _): model = fields?.model ?? model
        case ("GET", "cameras", nil) where id.isEmpty: return try json(cameras)
        case ("GET", "cameras", nil):
            let maker = makers[id] ?? ("Camera", tr("Mẫu chung"))
            return try json(CameraDetail(info: .init(manufacturer: maker.0, model: maker.1, firmware: "1.0", serial: "DEMO"),
                                         profiles: [.init(token: "main", name: tr("Chính"), width: 1920, height: 1080)], panTilt: id == "living", zoom: id == "living"))
        case ("GET", "cameras", "snapshot"): return picture(cameras.first { $0.id == id }?.name ?? "", of: id)
        case ("GET", "cameras", "sun"): return try json(Sun(areas: suns[id] ?? [], days: 9, minute: 630))
        case ("PUT", "cameras", "sun"):
            // What was there keeps its hours; a new place has nothing learned in this made-up home.
            let old = suns[id] ?? [], new = try JSONDecoder().decode(SunDraft.self, from: body ?? Data()).areas
            suns[id] = new.map { area in
                var area = area
                let known = old.first { $0.name == area.name }
                (area.hours, area.text) = (known?.hours ?? [], known?.text ?? tr("Gần đây chỗ này không có nắng"))
                return area
            }
            return try json(Sun(areas: suns[id] ?? [], days: 9, minute: 630))
        case ("GET", "cameras", "presets"): return try json([Choice(value: "1", label: tr("Cửa chính")), Choice(value: "2", label: "Sofa")])
        case (_, "cameras", "privacy"):
            guard let i = cameras.firstIndex(where: { $0.id == id }) else { break }
            struct Wish: Decodable { var minutes: Int; var sure: Bool }
            let wish = body.flatMap { try? JSONDecoder().decode(Wish.self, from: $0) }
            if method == "DELETE" { cameras[i].private = nil } else {
                if cameras[i].private == nil, wish?.sure != true, let kid = kids.first(where: { $0.cameras[id] != nil }), ProcessInfo.processInfo.environment["CHILD"] != nil { throw APIError(code: "child_watch", message: tr("Camera này đang theo dõi \(kid.name). Khi che, app không thấy và không báo được gì ở đây.")) }
                cameras[i].private = Cover(since: cameras[i].private?.since ?? Self.ago(0), until: (wish?.minutes ?? 0) > 0 ? Self.ago(-(wish?.minutes ?? 0)) : 0, by: user.name, lens: false)
            }
            return try JSONEncoder().encode(["private": cameras[i].private])
        case ("GET", "cameras", "recordings"):
            let query = items(of: path), from = Int(query["from"] ?? "") ?? 0, until = Int(query["until"] ?? "") ?? 0
            // Kept all day but for an hour at noon, with something happening now and then.
            let parts = [(0, 2), (3, 7), (7, 8), (8, 12), (13, 17), (17, 18), (18, 24)].map { first, last in
                Recording(start: from + first * 3600, end: min(until, from + last * 3600), event: last - first == 1)
            }
            return try json(Recordings(recordings: parts.filter { $0.end > $0.start }, private: [.init(start: from + 2 * 3600, end: min(until, from + 3 * 3600))].filter { $0.end > $0.start }))
        case ("POST", "cameras", "lookback"):
            let now = Int(Date().timeIntervalSince1970)
            search = Lookback(id: UUID().uuidString, state: "running", start: now - 86400, from: now - 86400, until: now)
            return try json(search)
        case ("GET", "lookbacks", "pictures"): 
            let fallen = parts.last == "after" || parts.last == "current" && (search?.at ?? 0) >= (search?.start ?? 0) + 18 * 3600
            return picture(fallen ? tr("Chậu đã mất") : tr("Còn chậu cây"), of: "gate", pot: !fallen)
        case ("GET", "lookbacks", _):
            // A pot fell six hours ago: hour by hour back, then halving the time in between.
            guard var next = search else { break }
            let change = next.start + 18 * 3600
            next.looked += 1
            if next.until - next.from == 86400 || next.from == next.start {
                next.at = next.until - 7200
                if next.at < change { next.from = next.at } else { next.until = next.at }
            } else if next.until - next.from > 60 {
                next.at = (next.from + next.until) / 2
                if next.at < change { next.from = next.at } else { next.until = next.at }
            } else { (next.state, next.sure) = ("found", true) }
            search = next
            return try json(next)
        case ("DELETE", "lookbacks", _): search = nil
        case ("PUT", "cameras", "tapo"):
            if let i = options[id]?.firstIndex(where: { $0.id == "vendor/tapo" }), let old = options[id]?[i] {
                options[id]?[i] = CameraOption(id: "tapo/people_detection", group: old.group, label: tr("Nhận diện người"), kind: "toggle", value: "true", min: 0, max: 0, step: 0, choices: [], confirm: false)
            }
            return Data()
        case ("GET", "cameras", "options"): return try json(options[id] ?? [])
        case ("PUT", "cameras", "options"):
            if let i = options[id]?.firstIndex(where: { $0.id == fields?.id }), options[id]?[i].kind != "action", let value = fields?.value { options[id]?[i].value = value }
        case ("POST", "cameras", nil):
            let camera = Camera(id: UUID().uuidString, name: fields?.name ?? "", url: fields?.url ?? "", username: fields?.username ?? "")
            cameras.append(camera)
            options[camera.id] = Self.options(for: "")
            return try json(camera)
        case ("PUT", "cameras", nil) where id == "places":
            guard let body, let order = try? JSONDecoder().decode(Sorts.Order<Int>.self, from: body) else { break }
            let open = users.contains { $0.name == "An" && $0.access?.places.contains(5) == true } // An sees all that is outside
            if open, !order.confirmed, cameras.contains(where: { $0.placeId != 5 && order.cameras[$0.id] == 5 }) { throw APIError(code: "access", message: tr("Sẽ xem được thêm: \("An").")) }
            for i in cameras.indices { cameras[i].placeId = order.cameras[cameras[i].id] ?? cameras[i].placeId }
        case ("PUT", "cameras", nil) where id == "environments":
            guard let body, let order = try? JSONDecoder().decode(Sorts.Order<String>.self, from: body) else { break }
            if !order.confirmed, order.cameras["yard"] == "indoor" { throw APIError(code: "stops", message: tr("Lời nhắc mưa sẽ tắt: \(tr("Dây phơi")).") + " " + tr("Vùng nắng sẽ ẩn và ngừng theo dõi ở: \(tr("Sân trước")).")) }
            for i in cameras.indices { if let to = order.cameras[cameras[i].id] { (cameras[i].environment, cameras[i].environmentGuess) = (to, to.isEmpty ? "outdoor" : "") } }
        case ("PUT", "cameras", nil):
            guard let i = cameras.firstIndex(where: { $0.id == id }) else { break }
            cameras[i] = Camera(id: id, name: fields?.name ?? "", url: fields?.url ?? "", username: fields?.username ?? "", placeId: cameras[i].placeId, environment: cameras[i].environment, environmentGuess: cameras[i].environmentGuess)
            return try json(cameras[i])
        case ("DELETE", "cameras", _):
            cameras.removeAll { $0.id == id }
            map.pins.removeAll { $0.cameraId == id }
        case ("GET", "scans", _): return scans[Int(id) ?? 0] ?? Data()
        case ("POST", "scans", _):
            scans[scans.count + 1] = body
            return try json(["id": scans.count])
        case ("GET", "map", _): return try json(map)
        case ("PUT", "map", _): if let body { map = try JSONDecoder().decode(HouseMap.self, from: body) }
        case ("GET", "layout", _): return try json(layout)
        case ("PUT", "layout", _): if let body { layout = try JSONDecoder().decode(Layout.self, from: body) }
        case ("GET", "events", "picture"):
            let camera = events.first { String($0.id) == id }
            return picture(camera?.cameraName ?? "", of: camera?.cameraId ?? "")
        case ("PUT", "events", "labels"), ("DELETE", "events", "labels"):
            guard let event = events.first(where: { String($0.id) == id }), let subject = subjects.first(where: { String($0.id) == parts.last }) else { break }
            labels[event.id] = (event.labels ?? []).filter { $0.subjectId != subject.id }
                + (method == "PUT" ? [EventLabel(subjectId: subject.id, name: subject.name, kind: subject.kind, guess: false)] : [])
        case ("GET", "subjects", _): return try json(subjects)
        case ("POST", "subjects", _), ("PUT", "subjects", _):
            guard let body, var subject = try? JSONDecoder().decode(Subject.self, from: body) else { break }
            if let i = subjects.firstIndex(where: { $0.id == subject.id }) { subjects[i] = subject } else {
                subject.id = (subjects.map(\.id).max() ?? 0) + 1
                subjects.append(subject)
            }
            return try json(subject)
        case ("DELETE", "subjects", _): subjects.removeAll { String($0.id) == id }
        case ("GET", "places", _): return try json(places)
        case ("POST", "places", _), ("PUT", "places", _):
            guard let body, var place = try? JSONDecoder().decode(Place.self, from: body) else { break }
            if let i = places.firstIndex(where: { $0.id == place.id }) { places[i] = place } else {
                place.id = (places.map(\.id).max() ?? 0) + 1
                places.append(place)
            }
            return try json(place)
        case ("DELETE", "places", _):
            guard let gone = places.first(where: { String($0.id) == id }) else { break }
            places.removeAll { $0.id == gone.id }
            for i in places.indices where places[i].parentId == gone.id { places[i].parentId = gone.parentId }
            for i in cameras.indices where cameras[i].placeId == gone.id { cameras[i].placeId = gone.parentId }
        case ("GET", "events", _):
            let query = items(of: path)
            if query["before"] != nil { return try json([CameraEvent]()) }
            return try json(events.filter { event in
                (query["camera"] ?? event.cameraId) == event.cameraId && (query["kind"] ?? event.kind) == event.kind && event.at < (query["until"].flatMap { Int($0) } ?? .max)
                    && (query["subject"] == nil || (event.labels ?? []).contains { String($0.subjectId) == query["subject"] })
            })
        case ("GET", "questions", _): return try json(Questions(enabled: true, questions: questions))
        case ("POST", "questions", nil):
            questions.append(Question(id: (questions.map(\.id).max() ?? 0) + 1, text: fields?.text ?? "", cameraId: fields?.cameraId ?? "", everyMinutes: fields?.everyMinutes ?? 0))
        case ("POST", "questions", _):
            if let i = questions.firstIndex(where: { String($0.id) == id }) {
                (questions[i].answer, questions[i].state, questions[i].answeredAt) = (tr("Đây là câu trả lời mẫu."), "unknown", Self.ago(0))
            }
        case ("DELETE", "questions", _): questions.removeAll { String($0.id) == id }
        case ("GET", "weather", _): return try json(spots)
        case ("GET", "watches", _): return try json(watches)
        case ("POST", "watches", _), ("PUT", "watches", _):
            guard let body, var watch = try? JSONDecoder().decode(Watch.self, from: body) else { break }
            if let i = watches.firstIndex(where: { $0.id == watch.id }) { watches[i] = watch } else {
                watch.id = (watches.map(\.id).max() ?? 0) + 1
                watches.append(watch)
            }
        case ("DELETE", "watches", _): watches.removeAll { String($0.id) == id }
        case ("GET", "alerts", _): return try json(alerts)
        case ("POST", "alerts", _): if let i = alerts.firstIndex(where: { String($0.id) == id }) { (alerts[i].takenBy, alerts[i].mine) = (tr("Bạn"), true) }
        case ("DELETE", "alerts", _): if let i = alerts.firstIndex(where: { String($0.id) == id }) { (alerts[i].takenBy, alerts[i].mine) = ("", false) }
        case ("POST", "ask", _): return try json(Answer(answer: tr("Đây là câu trả lời mẫu. Nhà của bạn sẽ được trả lời từ hình camera thật."), state: "unknown"))
        case ("POST", "discover", _):
            return try json([Found(url: "http://192.168.1.31/onvif/device_service", name: "", model: "ANNKE C800", brand: "annke", added: false),
                             Found(url: "http://192.168.1.32:2020/onvif/device_service", name: tr("Bếp"), model: "Tapo C210", brand: "tapo", added: false),
                             Found(url: "http://192.168.1.41/", name: "", model: "IPC-C22EP", brand: "imou", added: false, closed: true, new: true),
                             Found(url: cameras.first?.url ?? "http://192.168.1.33/", name: tr("Cổng"), model: "", brand: "hikvision", added: true)])
        case ("GET", "brands", _):
            return try json([Brand(id: "tapo", name: "TP-Link Tapo", account: tr("Tài khoản camera, không phải tài khoản TP-Link"),
                                   steps: [tr("Mở app Tapo, chọn camera, vào Cài đặt > Cài đặt nâng cao > Tài khoản camera."), tr("Tạo tên và mật khẩu, mỗi thứ từ 6 đến 32 ký tự và khác mật khẩu TP-Link. Đặt giống nhau trên mọi camera Tapo để thêm tất cả một lần."), tr("Nhập đúng tài khoản đó vào Buddy Vision.")],
                                   extras: tr("Sự kiện người, thú cưng, xe từ camera"))])
        case ("GET", "users", _): return try json(users)
        case ("POST", "users", nil):
            users.append(User(id: (users.map(\.id).max() ?? 0) + 1, provider: fields?.provider ?? "google", principal: fields?.principal ?? "", role: fields?.role ?? .viewer, name: fields?.principal ?? "", protected: false))
        case ("PUT", "users", "access"): if let i = users.firstIndex(where: { String($0.id) == id }), let body { users[i].access = try JSONDecoder().decode(Access.self, from: body) }
        case ("PUT", "users", _): if let i = users.firstIndex(where: { String($0.id) == id }), let role = fields?.role { users[i].role = role }
        case ("DELETE", "users", _): users.removeAll { String($0.id) == id }
        default: break
        }
        return Data("{}".utf8)
    }

    private func able(_ camera: Camera) -> Able {
        let has = camera.id == "gate" ? ("yes", Optional(true)) : camera.id == "yard" ? ("yes", false) : ("unknown", nil)
        return Able(cameraId: camera.id, readAt: Self.ago(60), can: [.init(id: "person", label: tr("Nhận diện người"), has: has.0, on: has.1), .init(id: "motion", label: tr("Phát hiện chuyển động"), has: "yes", on: true)])
    }

    private func items(of path: String) -> [String: String] {
        Dictionary((URLComponents(string: path)?.queryItems ?? []).map { ($0.name, $0.value ?? "") }) { $1 }
    }

    /// Until the person changes them: the family car is known, and now and then the AI thinks it sees Ba.
    private func names(_ event: Int, _ kind: String) -> [EventLabel] {
        let list = labels[event] ?? (kind == "vehicle" ? [EventLabel(subjectId: 2, name: "", kind: "", guess: false)] : event % 2 == 0 ? [EventLabel(subjectId: 1, name: "", kind: "", guess: true)] : [])
        return list.compactMap { label in subjects.first { $0.id == label.subjectId }.map { EventLabel(subjectId: $0.id, name: $0.name, kind: $0.kind, guess: label.guess) } }
    }

    /// Someone walks from the gate through the yard into the living room, again and again.
    private var events: [CameraEvent] {
        let route = ["gate", "yard", "living"].compactMap { id in cameras.first { $0.id == id } }
        guard !route.isEmpty else { return [] }
        let step = Int(Date().timeIntervalSince(started)) / 50
        return (0 ..< 12).map { i in
            let n = step - i + 1200
            let camera = route[n % route.count]
            let kind = i > 5 && n % 4 == 0 ? "vehicle" : "person"
            return CameraEvent(id: n, cameraId: camera.id, cameraName: camera.name, kind: kind, at: Int(started.timeIntervalSince1970) + (step - i) * 50, picture: true, labels: names(n, kind))
        }
    }

    private static func options(for id: String) -> [CameraOption] {
        func option(_ id: String, _ group: String, _ label: String, _ kind: String, _ value: String = "", _ choices: [Choice] = [], confirm: Bool = false) -> CameraOption {
            CameraOption(id: id, group: group, label: label, kind: kind, value: value, min: 0, max: 100, step: 1, choices: choices, confirm: confirm)
        }
        let ai = switch id {
        case "gate": [tr("Vượt hàng rào ảo"), tr("Xâm nhập vùng"), tr("Phát hiện khuôn mặt")]
        case "yard": [tr("Nhận diện người"), tr("Nhận diện xe"), tr("Vượt hàng rào ảo (Cổng phụ)")]
        default: [String]()
        }
        return [
            option("brightness", tr("Hình ảnh"), tr("Độ sáng"), "range", "50"),
            option("contrast", tr("Hình ảnh"), tr("Độ tương phản"), "range", "50"),
            option("ir", tr("Hình ảnh"), tr("Chế độ ngày đêm"), "choice", "AUTO", [.init(value: "ON", label: tr("Ban ngày")), .init(value: "OFF", label: tr("Ban đêm")), .init(value: "AUTO", label: tr("Tự động"))]),
        ] + ai.map { option($0, tr("AI trên camera"), $0, "toggle", "true") } + (id == "living" ? [option("vendor/tapo", tr("AI trên camera"), "Camera Tapo", "note", tr("Nhập mật khẩu TP-Link một lần để bật tắt nhận diện người, còi báo động và che ống kính tại đây."))] : []) + [
            option("system/time", tr("Hệ thống"), tr("Đồng hồ"), "action", "", [.init(value: "sync", label: tr("Đồng bộ giờ với máy chủ"))]),
            option("system/reboot", tr("Hệ thống"), tr("Khởi động lại"), "action", "", [.init(value: "reboot", label: tr("Khởi động lại camera"))], confirm: true),
        ]
    }

    /// A simple drawn scene: no real place or person appears in the demo.
    private func picture(_ name: String, of id: String, pot: Bool = false) -> Data {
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
            if pot {
                UIColor.systemGreen.setFill()
                context.cgContext.fillEllipse(in: CGRect(x: 542, y: 230, width: 76, height: 76))
                UIColor.systemBrown.setFill()
                context.fill(CGRect(x: 556, y: 300, width: 48, height: 50))
            }
            (tr("\(name) · hình mẫu") as NSString).draw(at: CGPoint(x: 28, y: 24), withAttributes: [.font: UIFont.monospacedSystemFont(ofSize: 28, weight: .semibold), .foregroundColor: UIColor.black])
        }
    }
}
