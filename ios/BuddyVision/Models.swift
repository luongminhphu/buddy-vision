import Foundation

nonisolated enum Role: String, Codable, CaseIterable, Identifiable {
    case viewer, operate = "operator", admin

    var id: Self { self }
    var label: String {
        switch self {
        case .viewer: tr("Người xem")
        case .operate: tr("Người vận hành")
        case .admin: tr("Quản trị viên")
        }
    }
    var detail: String {
        switch self {
        case .viewer: tr("Xem camera, sự kiện và nhận việc khi có cảnh báo")
        case .operate: tr("Xem, quay camera và chỉnh hình ảnh")
        case .admin: tr("Toàn quyền, gồm camera và người dùng")
        }
    }
}

nonisolated struct User: Codable, Identifiable {
    var id: Int
    var provider: String
    var principal: String
    var role: Role
    var name: String
    var protected: Bool
    var aiAllowed: Bool? // agreed that camera pictures go to the AI service
    var access: Access? // only in the list of people
}

nonisolated struct Provider: Codable, Identifiable {
    var id: String
    var name: String
}

/// Signs in with the face, finger or PIN of a device, in place of account and code.
nonisolated struct Passkeys: Codable {
    nonisolated struct Key: Codable, Identifiable {
        var id: String
        var name: String
        var createdAt, usedAt: Int // 0 for never used
    }

    var possible: Bool
    var passkeys: [Key]
}

/// Who is signed in, and what they watch right now. Admins only.
nonisolated struct Presence: Codable, Identifiable {
    nonisolated struct Watching: Codable {
        var cameraName: String
        var recording: Bool
    }

    var userId: Int
    var name: String
    var devices: Int
    var active: Bool
    var lastSeen: Int
    var watching: [Watching]
    var id: Int { userId }
}

/// Something a person did, as the server words it in the app's language.
nonisolated struct Activity: Codable, Identifiable {
    var id: Int
    var name: String
    var kind: String // signin, watch, replay or change
    var text: String
    var about: String
    var at: Int
    var endedAt: Int
    var date: Date { Date(timeIntervalSince1970: TimeInterval(at)) }
    var minutes: Int { ["watch", "replay"].contains(kind) ? Int((Double(endedAt - at) / 60).rounded()) : 0 }
}

nonisolated struct ServerInfo: Codable { var providers: [Provider] }
nonisolated struct SessionReply: Codable { var token: String?; var user: User; var ai: String?; var push: Bool? }

nonisolated struct Camera: Codable, Identifiable, Hashable {
    var id: String
    var name: String
    var url: String
    var username: String
    var offline: Bool?
    var events: String? // "failed" or "none" when the camera reports nothing
    var placeId: Int? // 0 when it is in no place
    var environment: String? // indoor, outdoor, or "" while nobody has said; an older server has none
    var environmentGuess: String? // only while nobody has said
    var `private`: Cover? // nobody may look now

    static func label(_ environment: String) -> String { environment == "indoor" ? tr("Trong nhà") : tr("Ngoài trời") }
}

nonisolated struct CameraDetail: Codable {
    nonisolated struct Info: Codable { var manufacturer, model, firmware, serial: String }
    nonisolated struct Profile: Codable, Hashable, Identifiable {
        var token: String
        var name: String
        var width: Int
        var height: Int
        var id: String { token }
    }
    var info: Info
    var profiles: [Profile]
    var panTilt: Bool
    var zoom: Bool // of the lens
}

nonisolated struct Choice: Codable, Hashable, Identifiable {
    var value: String
    var label: String
    var id: String { value }
}

nonisolated struct CameraOption: Codable, Identifiable {
    var id: String
    var group: String
    var label: String
    var kind: String
    var value: String
    var min: Double
    var max: Double
    var step: Double
    var choices: [Choice]?
    var confirm: Bool
}

nonisolated struct Found: Codable, Identifiable {
    var url: String
    var name: String
    var model: String
    var brand: String
    var added: Bool
    var maker: String? // in its own words, also when it is none of our brands
    var kind: String? // camera, ptz, doorbell or recorder
    var closed: Bool? // there, but not open to other apps yet
    var new: Bool? // it has no password yet, and gets its first one from here

    var id: String { url }
    var spoke: Int { Spoke.number(url) }
    var account: String { "\(brand)|\(spoke)\(new == true ? "|new" : "")" } // each brand has its own, and each home too
    static func isNew(_ account: String) -> Bool { account.hasSuffix("|new") }
    var host: String { Spoke.local(URL(string: url)?.host() ?? url) }
    var title: String { name.isEmpty ? (model.isEmpty ? "Camera \(host)" : model) : name }
}

nonisolated struct Brand: Codable, Identifiable {
    var id: String
    var name: String
    var account: String
    var steps: [String]
    var extras: String
}

nonisolated struct CameraEvent: Codable, Identifiable {
    var id: Int
    var cameraId: String
    var cameraName: String
    var kind: String
    var at: Int
    var picture: Bool?
    var labels: [EventLabel]?
    var late: Bool? // kept by another home while it was cut off
    var onlyMe: Bool? // nobody but an admin who marked themselves, so no alert was sent

    static let kinds = ["person", "vehicle", "pet", "face", "line", "intrusion", "tamper", "motion"]
    var date: Date { Date(timeIntervalSince1970: TimeInterval(at)) }
    var label: String { Self.label(kind) }
    var symbol: String { Self.symbol(kind) }
    static func label(_ kind: String) -> String {
        switch kind {
        case "person": tr("Có người")
        case "vehicle": tr("Có xe")
        case "pet": tr("Có thú cưng")
        case "face": tr("Có khuôn mặt")
        case "line": tr("Vượt hàng rào ảo")
        case "intrusion": tr("Xâm nhập vùng")
        case "tamper": tr("Camera bị che hoặc xoay")
        default: tr("Có chuyển động")
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "person": "figure.walk"
        case "vehicle": "car.fill"
        case "pet": "pawprint.fill"
        case "face": "face.smiling"
        case "line": "line.diagonal"
        case "intrusion": "square.dashed"
        case "tamper": "exclamationmark.triangle.fill"
        default: "waveform"
        }
    }
}

nonisolated struct Question: Codable, Identifiable {
    var id = 0
    var text: String
    var cameraId: String
    var everyMinutes: Int
    var answer = ""
    var state = ""
    var answeredAt = 0
}

nonisolated struct Questions: Codable { var enabled: Bool; var questions: [Question] }
nonisolated struct Answer: Codable { var answer: String; var state: String }

/// When the places drawn on a camera are in the sun.
nonisolated struct Sun: Codable {
    var areas: [SunArea] = []
    var days = 0 // clear days seen so far
    var minute = 0 // the time at home
}

nonisolated struct SunArea: Codable, Equatable {
    nonisolated struct Hours: Codable, Equatable { var from: Int, to: Int } // minutes after midnight

    var name: String
    var x = 0.35, y = 0.35, w = 0.3, h = 0.3 // shares of the picture
    var hours: [Hours] = []
    var text = ""
}

/// Something the house keeps an eye on.
nonisolated struct Watch: Codable, Identifiable, Equatable {
    var id = 0
    var kind = "door"
    var name = ""
    var cameraId: String
    var fromCameraId: String? // route: where the person was seen first; laundry: the camera that sees the rain, if another
    var minutes = 15 // route: the longest walk between the two cameras
    var from = "" // "22:00"; empty means all day
    var to = ""
    var enabled = true
    var switches: [Switching]? // lights and sirens to turn on as well; left out, the server keeps what it has

    nonisolated struct Switching: Codable, Equatable { var gadget, seconds: Int }

    static let kinds = ["door", "shutter", "light", "delivery", "person", "route"] // rain is set in Thời tiết hôm nay
    static func label(_ kind: String) -> String {
        switch kind {
        case "door": tr("Cửa, cổng")
        case "shutter": tr("Cửa cuốn")
        case "light": tr("Đèn")
        case "delivery": tr("Giao hàng")
        case "route": tr("Đi từ camera này sang camera khác")
        case "laundry": tr("Đồ đang phơi gặp mưa")
        default: tr("Có người")
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "door": "door.left.hand.open"
        case "shutter": "door.garage.open"
        case "light": "lightbulb.fill"
        case "delivery": "shippingbox.fill"
        case "route": "shoeprints.fill"
        case "laundry": "cloud.rain.fill"
        case "child_stranger": "person.fill.questionmark"
        case "child_avoid": "nosign"
        case "child_bedtime": "moon.fill"
        case "child_unseen": "eye.slash.fill"
        default: "figure.stand"
        }
    }

    /// Doors, shutters and lights are looked at again and again; the rest wait for the camera to see something.
    var looks: Bool { ["door", "shutter", "light"].contains(kind) }
    var summary: String {
        let hours = from.isEmpty ? tr("cả ngày") : tr("từ \(from) đến \(to)")
        switch kind {
        case "delivery": return tr("Báo khi có thể có người giao hàng, \(hours)")
        case "person": return tr("Báo khi camera thấy người, \(hours)")
        case "laundry": return tr("Báo khi có vẻ mưa mà đồ còn phơi, \(hours)")
        case "route": return tr("Báo khi có người đi từ camera này sang camera kia trong \(minutes) phút, \(hours)")
        default: return tr("Nhắc khi \(kind == "light" ? tr("bật") : tr("mở"))\(minutes > 0 ? tr(" quá \(minutes) phút") : ""), \(hours)")
        }
    }
}

nonisolated struct HouseAlert: Codable, Identifiable {
    var id: Int
    var text: String
    var kind: String
    var cameraId: String
    var cameraName: String
    var fromCameraId: String? // route and laundry
    var at: Int
    var takenBy: String
    var endedAt: Int
    var mine: Bool?

    var aboutChild: Bool { kind.hasPrefix("child_") }
    var date: Date { Date(timeIntervalSince1970: TimeInterval(at)) }
}

/// The scanned home, in metres with Y up, as RoomPlan reports it.
extension Camera {
    /// What keeps a camera from watching, if anything.
    var trouble: (label: String, symbol: String)? {
        if `private` != nil { return (tr("Riêng tư"), "eye.slash") }
        if offline == true { return (tr("Mất kết nối"), "video.slash") }
        return events == "failed" ? (tr("Không báo sự kiện"), "bell.slash") : nil
    }
    var fails: Bool { `private` == nil && trouble != nil } // covered on purpose is no fault
}

nonisolated struct HouseMap: Codable, Equatable {
    nonisolated struct Surface: Codable, Equatable {
        var kind: String
        var size: [Float]
        var transform: [Float]
    }
    nonisolated struct Pin: Codable, Equatable, Identifiable {
        var cameraId: String
        var x: Float = 0
        var y: Float = 2.2
        var z: Float = 0
        var heading: Float = 0
        var view: Float = 90
        var range: Float = 5
        var id: String { cameraId }
    }
    /// A 3D scan made with a phone, standing on the map. The model itself is fetched on its own.
    nonisolated struct Scan: Codable, Equatable, Identifiable {
        var id: Int // below zero until the server has it
        var name: String
        var x: Float = 0
        var y: Float = 0 // height of its floor
        var z: Float = 0
        var turn: Float = 0 // degrees around Y
        var min: [Float] // the box around the model before it is placed
        var max: [Float]
        var cut: Float = 0 // hides what is higher above its floor, 0 shows everything
    }
    var surfaces: [Surface] = []
    var pins: [Pin] = []
    var scans: [Scan]? // nil when the server shows none to this person, or has none

    var isEmpty: Bool { surfaces.isEmpty && (scans ?? []).isEmpty }
}

/// How one person arranged the app. The server keeps it, so the browser version matches.
nonisolated struct Layout: Codable, Equatable {
    var home = ["map", "cameras", "assistant", "events"]
    var tabs = ["home", "cameras", "events"]
    var hidden: [String] = [] // "home:events" is a section, "tab:events" a screen
    var cameras: [String] = []
    var tile = "large"
    var theme = "system"
    var accent = "blue"
    var logo: Data? // a small PNG shown in place of the app's own

    var shownHome: [String] { home.filter { !hidden.contains("home:\($0)") } }
    var shownTabs: [String] { tabs.filter { !hidden.contains("tab:\($0)") } }

    /// Cameras added since the last arrangement come last.
    func sorted(_ list: [Camera]) -> [Camera] {
        let place = Dictionary(cameras.enumerated().map { ($1, $0) }, uniquingKeysWith: { first, _ in first })
        return list.enumerated().sorted { (place[$0.element.id] ?? .max, $0.offset) < (place[$1.element.id] ?? .max, $1.offset) }.map(\.element)
    }
}

/// One node of the tree of sites, buildings, floors, rooms and open spaces.
nonisolated struct Place: Codable, Identifiable, Hashable {
    var id = 0
    var parentId = 0 // 0 at the top
    var kind: String
    var name = ""
    var address = "" // sites only

    static let kinds = ["site", "building", "floor", "room", "open"]
    static func label(_ kind: String) -> String {
        switch kind {
        case "site": tr("Địa điểm")
        case "building": tr("Toà nhà")
        case "floor": tr("Tầng")
        case "room": tr("Phòng")
        default: tr("Khoảng trống")
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "site": "mappin.and.ellipse"
        case "building": "building.2"
        case "floor": "square.3.layers.3d"
        case "room": "door.left.hand.closed"
        default: "tree"
        }
    }
    /// A place only holds smaller ones. A level may be skipped.
    static func rank(_ kind: String) -> Int { ["site": 1, "building": 2, "floor": 3][kind] ?? 4 }
}

nonisolated extension [Place] {
    /// Each place under the one that holds it, with its depth.
    var tree: [(Place, Int)] {
        func below(_ parent: Int, _ depth: Int) -> [(Place, Int)] {
            filter { $0.parentId == parent }.flatMap { [($0, depth)] + below($0.id, depth + 1) }
        }
        return below(0, 0)
    }

    /// The place and everything in it.
    func inside(_ id: Int) -> Set<Int> {
        filter { $0.parentId == id }.reduce(into: [id]) { $0.formUnion(inside($1.id)) }
    }

    /// "Nhà chính, Tầng 1, Bếp"
    func path(_ id: Int) -> String {
        guard let place = first(where: { $0.id == id }) else { return "" }
        return place.parentId == 0 ? place.name : "\(path(place.parentId)), \(place.name)"
    }
}

/// Which cameras one person may see. The server enforces it.
nonisolated struct Access: Codable, Equatable {
    var limited = false // false: every camera, those added later included
    var places: [Int] = [] // with everything inside them
    var cameras: [String] = []
}

/// Someone or something the household knows by name.
nonisolated struct Subject: Codable, Identifiable, Equatable {
    var id = 0
    var kind: String
    var name = ""
    var note = ""
    var auto = false
    var samples = 0
    var seen = 0 // 0 for never
    var faces: Int? // pictures of the face that are remembered
    var recent: People.Score? // the last 30 days, and the 30 before
    var before: People.Score?
    var learned: Int? // how many of them the app added by itself
    var faceSeen: [Int]? // pictures of cameras to remember the face from, while none is
    var looks: Int? // how often they were seen on earlier days, to suggest the name
    var adminId: Int? // the admin who said this is them, 0 for nobody
    var meByClothes: Bool? // their clothes are enough all day

    /// Tells that a name is an admin: the one who looks at it, or another.
    func mark(_ user: User?) -> String? { (adminId ?? 0) == 0 ? nil : adminId == user?.id ? tr("Tôi") : tr("Quản trị viên") }

    static let kinds = ["person", "vehicle", "pet", "object"]
    static func label(_ kind: String) -> String {
        switch kind {
        case "person": tr("Người")
        case "vehicle": "Xe"
        case "pet": tr("Thú cưng")
        default: tr("Đồ vật")
        }
    }
    static func symbol(_ kind: String) -> String {
        switch kind {
        case "person": "person.fill"
        case "vehicle": "car.fill"
        case "pet": "pawprint.fill"
        default: "shippingbox.fill"
        }
    }
}

nonisolated struct EventLabel: Codable, Hashable {
    var subjectId: Int
    var name: String
    var kind: String
    var guess: Bool // the AI's suggestion, which nobody confirmed yet
    var percent: Int? // how often guesses like it were right; 0 while nobody knows
}

nonisolated extension EventLabel {
    var title: String { guess ? tr("Có thể là \(name)") + ((percent ?? 0) > 0 ? ", \(percent ?? 0)%" : "") : name }
}

nonisolated extension CameraEvent {
    /// What this event can be named as. Movement may be anything.
    var labelKinds: [String] {
        switch kind {
        case "vehicle", "pet": [kind]
        case "person", "face", "intrusion", "line": ["person"]
        default: Subject.kinds
        }
    }
    var names: String? {
        guard let labels, !labels.isEmpty else { return nil }
        return labels.map { $0.title }.joined(separator: ", ")
    }
}
