import Foundation

/// Everything the app explains, in the words of the web version (server/web/guide.js): the pictures of Trợ giúp and the short tips behind each "?".
enum Guide {
    struct Chapter {
        var title: LocalizedStringResource
        var symbol: String
        var topics: [Topic]
    }

    struct Topic: Identifiable {
        var id: String
        var name: LocalizedStringResource? // the tip's title, where the question would sound like a fault
        var question: LocalizedStringResource
        var tip: LocalizedStringResource
        var note: LocalizedStringResource?
        var also = "" // words people search with
        var cover = 0
        var steps = true // else the pictures stand side by side, without numbers
        var page: Page?
        var shots: [LocalizedStringResource] // the pictures are guide-<id>-<number>, drawn by ios/pictures.mjs
    }

    /// Where a topic is done.
    enum Page {
        case firmware, known, notifications, ai, aiChip, reminders, channels, users, activity, account, order, router, update, backup, signin, problems, manage, rhythm, homes, gadgets, rules, look, domain, diagnosis, child, children, automations, weather, counter, imou

        var name: LocalizedStringResource {
            switch self {
            case .firmware: "Firmware"
            case .known: "Nhận diện"
            case .notifications: "Trên thiết bị này"
            case .ai: "Dịch vụ AI"
            case .aiChip: "Chip AI"
            case .reminders: "Lời nhắc"
            case .channels: "Kênh cảnh báo"
            case .users: "Người dùng"
            case .activity: "Nhật ký hoạt động"
            case .account: "Hồ sơ"
            case .order: "Sắp xếp"
            case .router: "Router"
            case .imou: "Imou"
            case .update: "Cập nhật"
            case .backup: "Sao lưu"
            case .signin: .signIns
            case .problems: "Nhật ký lỗi"
            case .manage: "Quản trị"
            case .rhythm: "Hoạt động thường nhật"
            case .gadgets: "Thiết bị thông minh"
            case .homes: .sites
            case .rules: "Quy tắc"
            case .look: "Giao diện"
            case .domain: "Tên miền"
            case .diagnosis: "Chẩn đoán"
            case .child, .children: "An toàn cho bé"
            case .automations: "Tự động hoá"
            case .weather: "Thời tiết hôm nay"
            case .counter: "Màn hình quầy"
            }
        }

        func opens(for role: Role) -> Bool { role == .admin || [.known, .notifications, .reminders, .account, .order, .rhythm, .look, .child, .weather].contains(self) || role == .operate && [.homes, .automations, .counter].contains(self) }
    }

    static func topic(_ id: String) -> Topic? { chapters.lazy.flatMap(\.topics).first { $0.id == id } }

    /// Words that camera makers use and few people know, by the end of an option's id.
    static func option(_ id: String) -> LocalizedStringResource? { options.first { id.range(of: $0.0, options: .regularExpression) != nil }?.1 }

    static let chapters: [Chapter] = [
        Chapter(title: "Camera", symbol: "web.camera", topics: [
            Topic(id: "add", question: "Thêm camera", tip: "Quét tem camera, để app tự tìm, hoặc tự nhập địa chỉ.", also: "hang brand quet scan ip", cover: 2, shots: [
                "Ở trang Camera, bấm dấu cộng.",
                "Có tem thì chọn Quét tem camera. Không thì chọn Tự tìm trong mạng, hoặc Tự nhập địa chỉ.",
                "Chọn camera vừa tìm thấy.",
                "Nhập tài khoản của camera. Chưa rõ thì mở Hướng dẫn theo hãng.",
            ]),
            Topic(id: "label", question: "Quét tem camera", tip: "Đưa điện thoại vào mã QR trên tem. App tự tìm camera và đăng nhập trong mạng nhà.", note: "Tem Imou và Ezviz có sẵn mật khẩu. Tem Dahua, Hikvision chỉ giúp tìm camera, còn tem Tapo thì chưa dùng được. Camera vừa đặt lại từ đầu phải cắm dây mạng.", also: "qr ma an toan safety code imou ezviz mat khau cuc bo local cloud tem nhan", cover: 1, shots: [
                "Bấm Thêm camera, rồi Quét tem camera.",
                "Đưa mã QR trên tem vào khung. Tem thường ở đáy camera.",
                "App tìm camera trong mạng nhà và tự đăng nhập.",
                "Camera chưa có mật khẩu? App đặt mã an toàn trên tem làm mật khẩu.",
            ]),
            Topic(id: "xiaomi", question: "Thêm camera Xiaomi", tip: "Đăng nhập tài khoản Xiaomi Home, rồi chọn camera.", note: "Xem hình và hỏi Trợ lý nhà được. Không báo sự kiện, không quay quét. Một số mẫu chưa được hỗ trợ.", also: "imilab mijia go2rtc", shots: [
                "Mở Thêm camera, chọn Thêm camera Xiaomi, IMILAB.",
                "Đăng nhập như trong app Xiaomi Home. Xiaomi có thể gửi một mã xác nhận.",
                "Bấm Thêm cạnh từng camera.",
            ]),
            Topic(id: "homes", name: "Nhà từ xa", question: "Xem camera ở nhà khác", tip: "Cắm một Raspberry Pi ở nhà đó. Nó tự nối về đây, không phải chỉnh router.", note: "Nhà đó mất mạng thì tạm không xem được. Có mạng lại, thiết bị tự nối.", also: "spoke hub nha ba me tu xa raspberry pi cau noi", page: .manage, shots: [
                "Ở Quản trị, bấm Thêm nhà, đặt tên rồi tải ảnh thẻ nhớ.",
                "Ghi file vào thẻ nhớ bằng Raspberry Pi Imager.",
                "Ở nhà đó: lắp thẻ, cắm dây mạng và nguồn. Khoảng 2 phút là nối xong.",
                "Bấm vào nhà đó, rồi Thêm camera ở đây. Camera nhà đó hiện chung với camera của bạn.",
            ]),
            Topic(id: "onvif", question: "ONVIF là gì", tip: "ONVIF là tiếng nói chung giúp một app dùng được camera nhiều hãng.", steps: false, shots: [
                "Một app xem được camera của nhiều hãng.",
                "Không tìm thấy camera? Bật ONVIF trong trang của camera.",
            ]),
            Topic(id: "areas", question: "Chia camera theo khu vực", tip: "Gom camera theo nhà, tầng, phòng hoặc sân, để dễ tìm và dễ chia quyền xem.", also: "tang phong san vuon", cover: 1, shots: [
                "Ở trang Camera, bấm Chia khu vực rồi thêm nhà, tầng, phòng, sân.",
                "Đánh dấu một hay nhiều camera rồi chọn khu vực.",
            ]),
            Topic(id: "environment", question: "Camera trong nhà và ngoài trời", tip: "Camera trong nhà không hiện phần nắng mưa. App gợi ý theo tên và khu vực.", note: "Chuyển vào trong nhà thì lời nhắc mưa của camera đó tắt. Vùng nắng đã vẽ được giữ lại.", also: "indoor outdoor phan loai nang mua", shots: [
                "Ở trang Camera, bấm Sửa khu vực, đánh dấu camera rồi chọn loại, hoặc dùng gợi ý.",
                "Chỉ camera ngoài trời có phần Thời tiết hôm nay.",
            ]),
            Topic(id: "camera-lost", question: "Camera mất kết nối", tip: "Thường do mất điện, khác mạng với máy chủ hoặc sai mật khẩu.", note: "Router đổi địa chỉ của camera? Máy chủ thường tự tìm lại trong vài phút.", also: "mat khau password wifi mat mang offline", shots: [
                "Xem camera có điện không.",
                "Camera và máy chủ phải cùng một mạng.",
                "Mở camera, bấm nút ba chấm, chọn Sửa kết nối rồi nhập lại mật khẩu.",
            ]),
            Topic(id: "no-events", question: "Camera không báo sự kiện", tip: "Vẫn xem được hình nhưng không báo khi có người, thường do tài khoản camera.", note: "Vài camera không báo sự kiện được. Bạn vẫn xem trực tiếp như thường.", also: "chuyen dong", shots: [
                "Có người mà không báo: sai mật khẩu, hoặc tài khoản chưa có quyền dùng ONVIF.",
                "Mở camera, bấm nút ba chấm, chọn Sửa kết nối rồi nhập lại.",
            ]),
            Topic(id: "advanced", question: "Các tuỳ chọn Nâng cao", tip: "Chỉ hiện những gì camera này hỗ trợ. Đổi nhầm thì chọn lại giá trị cũ.", also: "wdr nguoc sang fps bitrate chat luong hinh", steps: false, shots: [
                "Chống ngược sáng (WDR): thấy rõ cả chỗ tối và chỗ nắng.",
                "Khung hình mỗi giây: càng cao càng mượt. Nhà ở chỉ cần 15.",
                "Chất lượng: càng nét thì thẻ nhớ càng mau đầy.",
                "Ngõ ra: chỗ nối còi hoặc cổng điện vào camera.",
                "Vị trí gốc: hướng camera quay về sau khi bạn điều khiển.",
            ]),
            Topic(id: "tapo", question: "Điều khiển camera Tapo", tip: "Nhập mật khẩu TP-Link một lần để bật tắt AI, còi và che ống kính.", note: "Nhập sai nhiều lần, camera tự khoá đăng nhập một lúc. Firmware mới của Tapo có thể đổi cách đăng nhập, khi đó app sẽ báo.", also: "tp-link tapo nguoi human person coi siren che ong kinh privacy", steps: false, shots: [
                "Mở Nâng cao của camera Tapo, bấm Nhập mật khẩu TP-Link.",
                "Điền mật khẩu của app Tapo, bấm Thử và lưu.",
                "Bật tắt nhận diện người, che ống kính ngay tại đây.",
            ]),
            Topic(id: "target", question: "Chỉ báo khi thấy người hoặc xe", tip: "Camera Hikvision và Annke đời mới bỏ qua cây lay, mưa và ánh đèn.", note: "Chỉ hiện với camera tự phân biệt được người và xe. Vùng cần canh thì vẽ trong trang của camera.", also: "hikvision annke acusense nguoi xe human vehicle loc chuyen dong", steps: false, shots: [
                "Trong Nâng cao, bật Phát hiện chuyển động.",
                "Ở Chỉ báo chuyển động của, chọn Người.",
            ]),
            Topic(id: "imou", question: "Kết nối camera Imou", tip: "Kết nối Imou một lần để bật tắt nhận diện người và xem lại bản ghi ngay trong app.", note: "Cần Internet, vì lệnh và bản ghi xem lại đi qua máy chủ của Imou. Imou giới hạn số lượt gọi và lưu lượng miễn phí. Mẫu nào Imou không cho phép thì app nói rõ.", also: "imou life lechange nguoi human person app id secret xem lai the nho playback", page: .imou, shots: [
                "Ở trang của Imou, chép App ID và App Secret.",
                "Dán vào Cài đặt, bấm Thử và kết nối.",
                "Mở Nâng cao của camera để bật tắt nhận diện người.",
                "Bấm Xem lại để xem bản ghi trên thẻ nhớ của camera.",
            ]),
            Topic(id: "firmware", question: "Nâng cấp firmware camera", tip: "Bản mới sửa lỗi và vá bảo mật. Quản trị viên xác nhận từng camera.", also: "cap nhat phien ban", page: .firmware, shots: [
                "Có bản mới thì app báo ngay ở Firmware.",
                "Không hỏi được hãng? Tải file từ trang của hãng: đúng model, đúng phiên bản phần cứng, đúng vùng bán.",
                "Bấm Tải file lên, rồi xác nhận từng camera.",
            ]),
        ]),
        Chapter(title: "Xem", symbol: "clock.arrow.circlepath", topics: [
            Topic(id: "privacy", name: "Riêng tư", question: "Che camera khi cần riêng tư", tip: "Bấm con mắt để che camera: cả nhà không ai xem được. Bấm lần nữa để mở lại.", note: "App chỉ chặn phần xem trong app, nên camera hoặc đầu ghi có thể vẫn ghi hình. Camera Dahua, Imou nào tự che được ống kính thì app bảo nó che luôn. Trong lúc che, An toàn cho bé, Hoạt động thường nhật và Tự động hoá không biết gì từ camera đó. Người xem không bấm được con mắt.", also: "privacy con mat che cam tat camera an hinh rieng tu len mask", shots: [
                "Bấm con mắt ở góc hình để che camera.",
                "Hình tắt với cả nhà. Bấm lần nữa để mở lại.",
                "Muốn camera tự mở lại, vào camera đó và chọn sau bao lâu.",
                "Trong lúc che, app không gửi hình cho AI và không ghi sự kiện.",
                "Đoạn đã che cũng không xem lại được trong app.",
            ]),
            Topic(id: "play-all", name: "Phát tất cả", question: "Xem toàn cảnh mọi camera", tip: "Phát hình trực tiếp của mọi camera trên một màn hình, bằng hình nhẹ nhất của từng camera.", note: "Hình nhẹ nên không nét bằng khi mở riêng một camera, và không có tiếng. Camera mất kết nối hoặc đang che riêng tư thì không phát. Nhiều camera cùng phát tốn nhiều dữ liệu hơn khi dùng 4G.", also: "play all toan canh tat ca camera luoi do phan giai thap grid wall", cover: 1, shots: [
                "Ở trang Camera, bấm Phát tất cả.",
                "Mọi camera cùng phát, xếp vừa một màn hình.",
                "Bấm một hình để xem nét. Quay lại thì mọi camera phát tiếp.",
            ]),
            Topic(id: "several", name: "Xem nhiều camera", question: "Xem nhiều camera cùng lúc", tip: "Chọn camera ở Thêm khung nhỏ để đặt tới 2 khung lên hình lớn. Bấm Cửa sổ nổi để xem 2 camera khi đang dùng ứng dụng khác.", note: "Mỗi lần một cửa sổ nổi, không có tiếng, và đóng theo khi bạn đóng hẳn Buddy Vision. Cửa sổ nổi vẫn hiện khi app đang khoá, nên hãy đóng nó trước khi đưa iPhone cho người khác.", also: "picture in picture pip hinh trong hinh cua so noi hai camera", cover: 2, steps: false, shots: [
                "Mở một camera, bấm Thêm khung nhỏ rồi chọn camera.",
                "Bấm khung nhỏ để đổi lên hình lớn, bấm dấu x để đóng.",
                "Cửa sổ nổi luôn nằm trên ứng dụng khác, tới 2 camera.",
            ]),
            Topic(id: "snapshot", name: "Chụp ảnh", question: "Chụp và gửi ảnh từ camera", tip: "Chụp một ảnh từ camera. Trên điện thoại, bảng chia sẻ mở ra ngay để gửi hoặc lưu.", note: "Trên máy tính, ảnh được lưu vào thư mục tải về. Ảnh đã gửi đi thì app không lấy lại được.", also: "chia se share gui anh zalo messenger luu hinh snapshot", cover: 1, shots: [
                "Mở camera, bấm Chụp ảnh.",
                "Chọn nơi gửi trong bảng chia sẻ, hoặc lưu ảnh vào máy.",
            ]),
            Topic(id: "replay", question: "Xem lại hình đã ghi", tip: "Phát hình đã ghi trên thẻ nhớ của camera hoặc đầu ghi.", note: "Hình nằm trên thẻ nhớ hoặc đầu ghi. Máy chủ không giữ bản sao.", also: "playback the nho ban ghi", cover: 1, shots: [
                "Mở camera, bấm Xem lại.",
                "Chọn ngày, rồi bấm vào thanh thời gian. Vạch vàng là lúc có sự kiện.",
            ]),
            Topic(id: "rewind", question: "Rewind khác Xem lại thế nào", tip: "Rewind tìm lúc một chỗ trên hình thay đổi, khi bạn chưa biết chuyện xảy ra lúc nào.", also: "checkpoint tim", cover: 1, steps: false, shots: [
                "Xem lại: bạn đã biết lúc cần xem.",
                "Rewind: khoanh chỗ cần tìm, như chậu cây.",
                "Rewind tìm ra lúc chỗ đó đổi.",
            ]),
            Topic(id: "no-recordings", question: "Không có bản ghi", tip: "Camera cần thẻ nhớ hoặc đầu ghi, và đang bật ghi hình.", note: "Một số camera không cho app khác đọc bản ghi.", also: "the nho sd dau ghi", shots: [
                "Gắn thẻ nhớ hoặc nối đầu ghi, rồi bật ghi hình trên camera.",
                "Vào app hoặc trang của hãng, xem thẻ còn tốt không.",
            ]),
            Topic(id: "map", name: "Bản đồ nhà", question: "Đọc bản đồ nhà", tip: "Vùng vàng là nơi camera vừa phát hiện. Bấm mũi tên ở góc để mở lớn và xoay.", note: "Bản đồ cho biết khu vực, không phải vị trí chính xác.", also: "3d mo hinh", steps: false, shots: [
                "Vùng vàng: camera vừa phát hiện ở đó.",
                "Chấm vàng: có người đi từ camera này sang camera khác.",
                "Bấm mũi tên ở góc, rồi kéo để xoay, chụm để phóng.",
            ]),
            Topic(id: "names", question: "Đặt tên cho người, xe, vật nuôi", tip: "Đặt tên để sự kiện ghi rõ là ai, thay vì chỉ có người.", note: "App nhận ra người theo quần áo trong ngày, những ngày sau chỉ gợi ý tên. Muốn nhận ra chắc hơn thì cho app nhớ khuôn mặt.", also: "doi ten nguoi quen", page: .known, shots: [
                "Mở một sự kiện có ảnh, bấm Đặt tên.",
                "Bật AI gợi ý, lần sau app đoán tên và chờ bạn xác nhận.",
            ]),
            Topic(id: "people", name: "Nhận ra người", question: "App tự nhận ra ai đang ở trước camera", tip: "App gom ảnh của cùng một người. Bạn đặt tên một lần, lần sau app tự nhận ra.", note: "Người rất xa, bị che hoặc quá tối vẫn có thể bị sót, con vật đôi khi bị nhận nhầm là người. App có thể nhầm, nên tên app đoán luôn chờ bạn xác nhận. Không thấy rõ mặt thì chỉ nhận ra theo quần áo trong ngày. Những ngày sau app chỉ gợi ý tên theo dáng và quần áo đã thấy, nên người mặc đồ mới có thể không được gợi ý. Gợi ý này không tắt cảnh báo và không chạy luồng nào. Khuôn mặt chỉ được nhớ khi người đó đồng ý, trẻ em thì bố mẹ đồng ý. Đừng dùng để mở cửa hay thay người trông trẻ.", also: "nhan dien nguoi khuon mat face human detection identity danh tinh nguoi la nguoi nha tre em dong y", cover: 1, page: .known, shots: [
                "Có chuyển động, máy chủ tìm người trong cả hình rồi nhìn gần chỗ đó. Camera không cần tính năng này.",
                "Ở Nhận diện, bấm Đặt tên cho người chưa rõ là ai.",
                "Muốn nhận ra cả những ngày sau, bấm Khuôn mặt, đánh dấu đồng ý rồi chụp 3 ảnh.",
                "Camera đã thấy rõ mặt thì không cần chụp. Bấm Nhớ khuôn mặt, xem lại ảnh rồi đánh dấu đồng ý.",
                "App đoán đúng thì bấm Đúng. Sai thì bấm Không phải.",
                "Dùng tên trong Tự động hoá: khi nhận ra ai, khi có người chưa quen, hoặc khi không thấy ai ở nhà.",
            ]),
            Topic(id: "learning", name: "Tự học", question: "App nhận ra người nhà chính xác dần", tip: "Mỗi lần bạn bấm Đúng hoặc Không phải, app học thêm. Không cần làm gì khác.", note: "App chỉ học khuôn mặt của người đã đồng ý. Ảnh và đặc điểm của người chưa đặt tên bị xoá sau 3 ngày. Số % chỉ hiện khi có ít nhất 10 lần trả lời. Tỉ lệ đoán đúng chỉ tính những lần bạn trả lời, nên có tuần tăng, có tuần giảm. Anh chị em giống nhau thì app có lúc chưa chắc và hỏi lại. Camera xa, tối hoặc không thấy mặt thì học thêm cũng khó đúng.", also: "tu hoc hoc dan do chinh xac ai learning accuracy engine thong minh", cover: 3, page: .known, shots: [
                "App đoán tên. Bấm Đúng thì app nhớ thêm khuôn mặt ở góc đó, ánh sáng đó. Đặt tên ở danh sách sự kiện cũng vậy.",
                "Bấm Không phải thì app quên điều vừa học sai.",
                "Khi nhận ra rất chắc, app tự nhớ thêm, nhiều nhất 2 ảnh mỗi ngày cho một người.",
                "Số % cạnh tên là app hay đúng bao nhiêu với lần đoán như vậy. Cột bên dưới là tỉ lệ từng tuần.",
            ]),
            Topic(id: "strangers", name: "Người lạ ban đêm", question: "Báo khi có người lạ trong nhà hoặc quanh nhà lúc đêm", tip: "Vào Cài đặt, Tự động hoá, nhóm Gia đình, rồi bấm Dùng mẫu này. Đổi được giờ và số phút.", note: "Ban đêm hình tối, app có thể không nhìn ra người nhà và vẫn báo. Người nhà nên nhớ khuôn mặt, hoặc được đặt tên từ ảnh đêm đó. App chỉ canh camera đang bật tìm người và không che riêng tư. Ngoài trời, người ở quá xa hoặc quá tối thì app có thể không đếm được thời gian. Đây không phải hệ thống báo trộm.", also: "nguoi la dem trom dot nhap lang vang quanh quan rinh stranger night burglar loitering intruder", page: .automations, shots: [
                "Trong nhà: thấy ai không phải người nhà từ 0 giờ đến 6 giờ là báo ngay.",
                "Ngoài trời: người lạ quanh quẩn từ 20 phút mới báo. Người đi ngang qua thì không.",
                "Chọn một trong hai mẫu ở nhóm Gia đình, rồi Lưu và bật.",
                "Là người nhà thì đặt tên ở Nhận diện, để đêm đó app nhớ.",
            ]),
            Topic(id: "ai-chip", name: "Chip AI", question: "Dùng chip AI để tìm người", tip: "Có chip Hailo-8 thì chip tìm người thay cho bộ xử lý. App tự nhận ra chip và tự tải thứ nó cần.", note: "Phần này chưa được thử trên chip thật. Mới dùng được Hailo-8. Trên Linux, app chỉ dùng được chip khi hệ điều hành giao chip cho app. Khuôn mặt vẫn do bộ xử lý nhận ra. Tệp của Hailo do máy chủ tải thẳng từ hãng, theo giấy phép của hãng.", also: "hailo hailo-8 npu tang toc nhan dien nguoi raspberry pi 5 m.2 accelerator", page: .aiChip, shots: [
                "Tắt máy chủ, gắn chip Hailo-8 rồi bật lên. App tự nhận ra chip.",
                "Lần đầu, máy chủ tự tải tệp cho chip từ Hailo, khoảng 6 MB.",
                "Mở Chip AI để xem chip có đang chạy không.",
                "Chip lỗi thì bộ xử lý tìm người thay ngay. Xem lý do rồi bấm Thử lại.",
            ]),
            Topic(id: "me", name: "Tôi", question: "App không cảnh báo khi chỉ có tôi", tip: "Đánh dấu tên của bạn là Tôi. App nhận ra chắc chắn chỉ có bạn thì không báo.", note: "App chưa chắc, hoặc có người khác đi cùng, thì vẫn cảnh báo. An toàn cho bé không thay đổi. Cảnh báo có người tới chậm hơn vài giây. Lời nhắc có bật đèn thì đèn vẫn sáng khi bạn về.", also: "toi admin quan tri vien loai tru bo qua canh bao nham myself exclude", cover: 2, page: .known, shots: [
                "Ở Nhận diện, bấm dấu ba chấm cạnh tên của bạn, rồi bấm Đây là tôi.",
                "Chụp 3 ảnh khuôn mặt để app nhận ra bạn chắc chắn.",
                "Chỉ có bạn thì app không báo. Có thêm người khác thì vẫn báo.",
                "Trong Tự động hoá, mỗi luồng tự chọn bỏ qua Tôi hay vẫn chạy.",
            ]),
        ]),
        Chapter(title: "Quản trị", symbol: "network", topics: [
            Topic(id: "manage", name: "Quản trị", question: "Quản lý Hub và các Spoke", tip: "Hub là máy chủ này. Spoke là thiết bị nhỏ ở nơi khác. Đường xanh là nối tốt, đường đứt là mất kết nối.", note: "Spoke cài trên Windows chưa báo được bộ nhớ, ổ đĩa và nhiệt độ. Cập nhật hệ điều hành làm camera ở đó ngắt vài phút, và không thay phần khởi động có sẵn trong Raspberry Pi.", also: "management hub spoke ha tang so do mang suc khoe health zero touch cap nhat tu xa van phong nha xuong", page: .manage, shots: [
                "Màu của mỗi nơi cho biết sức khoẻ: xanh là ổn, vàng là cần xem, đỏ là mất kết nối.",
                "Bấm vào một nơi để thông số nở ra quanh nó. Trên máy tính, rê chuột là thấy nhanh.",
                "Bấm Xem chi tiết để có biểu đồ và cảm biến ở đó.",
                "Bản mới tới một nơi trước. Nơi đó chạy ổn thì các nơi khác mới theo.",
                "Hệ điều hành mới được chạy thử. Không ổn thì Spoke tự quay lại bản cũ.",
                "Quy tắc và cảm biến được gửi tới từng Spoke, nên mất mạng nó vẫn tự làm việc.",
            ]),
            Topic(id: "second", name: "Hub phụ", question: "Hub hỏng thì sao", tip: "Một máy thứ hai chép mọi thay đổi của Hub ngay lập tức, và thay được khi Hub hỏng.", note: "Hai máy ở cùng một nhà thì mất điện hoặc mất Internet cả nhà vẫn ngừng cả hai. Dữ liệu của vài giây cuối có thể mất khi Hub hỏng đột ngột. Cần tên miền trên Cloudflare, hai máy cùng loại chip. File sao lưu nằm riêng ở từng máy.", also: "du phong high availability ha may chu thu hai ban sao failover mat dien hong may dia chi dung chung", cover: 1, page: .manage, shots: [
                "Trong Quản trị, bấm Thêm Hub phụ. App tạo sẵn lệnh cài cho máy thứ hai.",
                "Hub phụ chép mọi thay đổi ngay khi có. Đường xanh là hai máy giống nhau.",
                "Mở cổng trong router tới địa chỉ dùng chung. Hub nào đang chạy thì giữ địa chỉ đó.",
                "Muốn bảo trì máy đang chạy: bấm Chuyển sang Hub phụ. Camera ngắt khoảng nửa phút.",
                "Hub hỏng thì sau khoảng 4 phút Hub phụ tự thay, và quản trị viên nhận thông báo.",
                "Máy cũ bật lại thì tự thành Hub phụ và chép lại dữ liệu.",
            ]),
            Topic(id: "lock", name: "Khoá Spoke", question: "Thiết bị ở nhà khác bị lấy mất", tip: "Thiết bị ở nhà khác bị lấy mất? Khoá lại là nó không nối vào đây được nữa. Camera và sự kiện vẫn giữ.", note: "Người lấy thẻ nhớ vẫn có thể đọc mật khẩu camera trên đó, nên hãy đổi mật khẩu camera. Sau khi mở khoá, thiết bị có thể mất tới 10 phút để nối lại.", also: "khoa spoke mat trom lay cap thiet bi bao mat stolen lock revoke thu hoi mo khoa", cover: 1, page: .manage, shots: [
                "Trong Quản trị, mở chi tiết nơi đó, bấm nút ba chấm rồi Khoá Spoke.",
                "Thiết bị bị ngắt ngay. Camera, sự kiện và cài đặt vẫn giữ.",
                "Mất hẳn thì bấm Thay thiết bị để tạo thẻ nhớ mới, rồi đổi mật khẩu các camera ở đó.",
            ]),
            Topic(id: "sensors", name: "Cảm biến", question: "Theo dõi thiết bị và nhiệt độ ở mỗi nơi", tip: "Hub và Spoke tự hỏi thiết bị trong mạng của mình mỗi 30 giây, và chỉ báo về khi có thay đổi.", note: "Đọc được số đo từ thiết bị trả lời JSON qua HTTP, như Shelly và Tasmota. Cảm biến Zigbee, cửa, rò nước và khói thì nối qua Cổng thiết bị. Đồng hồ điện và máy móc thì xem chủ đề Modbus.", also: "sensor kho lanh may in shelly tasmota nha thong minh van phong nha xuong nhiet do", cover: 1, page: .manage, shots: [
                "Bấm Thêm cảm biến, chọn thiết bị app tìm thấy.",
                "Theo dõi máy còn hoạt động không, hoặc một số đo như nhiệt độ.",
                "Vượt mức bạn đặt hoặc thiết bị im lặng thì quản trị viên nhận thông báo.",
            ]),
            Topic(id: "modbus", name: "Modbus", question: "Đọc đồng hồ điện, máy móc qua Modbus", tip: "Đọc số đo từ đồng hồ điện, inverter điện mặt trời, máy trong xưởng qua Modbus TCP. App chỉ đọc, không bao giờ điều khiển máy.", note: "Máy phải nằm trong mạng của Hub hoặc Spoke. Thiết bị chỉ có dây RS485 cần một bộ chuyển sang Modbus TCP. Modbus không có mật khẩu, nên để máy trong mạng riêng. Hub và Spoke hỏi mỗi 30 giây, đừng dùng thay thiết bị an toàn của máy.", also: "modbus tcp rtu rs485 plc scada nha xuong dong ho dien bien tan nang luong mat troi sunspec eastron chint abb orno thanh ghi register", page: .manage, shots: [
                "Bấm Thêm cảm biến, chọn thiết bị có chữ Modbus.",
                "Ở ô Theo dõi gì, chọn số đo qua Modbus, rồi bấm Đọc thử.",
                "Đồng hồ app đã biết thì tự hiện điện áp, công suất, điện đã dùng.",
                "Máy khác: nhập số thanh ghi trong tài liệu, chọn số giống trên màn hình của máy.",
                "Đặt mức cao, mức thấp. Vượt mức thì quản trị viên nhận tin, và Tự động hoá bật được đèn, còi.",
            ]),
            Topic(id: "monitor", name: "Sức khoẻ camera", question: "Camera có chạy ổn định không", tip: "Camera nào hay mất kết nối, trả lời chậm hay gửi nhiều dữ liệu.", note: "Số liệu giữ 7 ngày. Nhiều camera gia đình không có SNMP.", also: "giam sat monitor bang thong luu luong snmp netflow", page: .manage, shots: [
                "Khoảng 30 giây một lần, máy chủ đo từng camera. Camera có vấn đề đứng đầu.",
                "Bấm vào một camera để thấy tốc độ trả lời, kết nối và lưu lượng. Xem chi tiết có biểu đồ.",
                "Muốn thấy tổng lưu lượng: bật SNMP trên camera, rồi bấm Thiết lập SNMP.",
                "Nhà dùng UniFi: kết nối ở Cài đặt, Router để thấy lưu lượng mọi camera.",
            ]),
            Topic(id: "unifi", name: "Kết nối UniFi", question: "UniFi không kết nối được", tip: "Nối UniFi bằng tài khoản chỉ xem, để biết lưu lượng của từng camera.", note: "Thiếu camera trong danh sách? Có thể nó cắm vào switch không phải của UniFi.", also: "router ubiquiti", page: .router, shots: [
                "Nhập địa chỉ trang UniFi trong mạng nhà, ví dụ 192.168.0.1.",
                "Tạo trong UniFi một admin riêng chỉ xem, bật Restrict to Local Access Only, không bật xác thực hai lớp.",
                "Nhập sai nhiều lần thì UniFi khoá tạm. Chờ 15 phút, rồi bấm Kiểm tra lại.",
            ]),
            Topic(id: "abroad", question: "Camera gửi dữ liệu tới nước nào", tip: "Router báo cho máy chủ biết mỗi camera nói chuyện với nước nào.", note: "Gửi ra nước ngoài chưa chắc có hại: nhiều hãng đặt máy chủ xem từ xa ở nước khác.", also: "netflow ipfix sflow nuoc ngoai trung quoc ip", cover: 1, page: .router, shots: [
                "Ở Cài đặt, Router, bật nhận dữ liệu rồi làm theo các bước cho hãng router của bạn.",
                "Vài phút sau, mỗi camera hiện các nước nó gửi tới.",
                "Chưa thấy gì? Xem lại địa chỉ nhận và cổng trong router, rồi tường lửa của máy chủ.",
            ]),
        ]),
        Chapter(title: "Thông báo", symbol: "bell", topics: [
            Topic(id: "no-notifications", name: "Thông báo", question: "Không nhận được thông báo", tip: "Mỗi điện thoại cần bật riêng.", also: "canh bao chuong im lang", page: .notifications, shots: [
                "Mở Cài đặt, Thông báo rồi bật trên từng thiết bị.",
                "Xem máy có chặn thông báo hoặc đang ở chế độ không làm phiền không.",
            ]),
            Topic(id: "reminders", question: "Nhắc cửa, đèn và giao hàng", tip: "Nhắc cả nhà khi cửa mở quá lâu, đèn còn sáng hoặc có người giao hàng.", also: "cong cua cuon", cover: 1, page: .reminders, shots: [
                "Quản trị viên chọn camera nhìn rõ cửa hoặc đèn, rồi đặt thời gian.",
                "Có việc thì điện thoại cả nhà cùng báo.",
                "Ai bấm Để tôi lo thì cả nhà biết đã có người lo.",
            ]),
            Topic(id: "channels", question: "Gửi cảnh báo vào email, Teams, Discord", tip: "Gửi thêm cảnh báo của nhà tới email, Teams hoặc Discord.", note: "Ai đọc được kênh sẽ thấy cảnh báo của mọi camera. Hãy chọn kênh riêng của nhà.", also: "webhook", page: .channels, shots: [
                "Quản trị viên nhập nơi nhận.",
                "Bấm Gửi thử, rồi mở kênh xem tin đã tới chưa.",
            ]),
            Topic(id: "mailbox", question: "Thiết lập hộp thư gửi", tip: "Địa chỉ máy chủ dùng để gửi cảnh báo và mã đăng nhập, khác với nơi nhận.", note: "Gmail, iCloud và Yahoo không nhận mật khẩu thường ngày, Zoho cũng vậy khi bật xác minh 2 bước. Chưa thấy thư thì xem mục thư rác.", also: "smtp gmail icloud yahoo zoho mat khau ung dung", page: .channels, shots: [
                "Chọn dịch vụ thư, nhập địa chỉ email đầy đủ và mật khẩu ứng dụng.",
                "Máy chủ gửi một thư thử, và chỉ lưu khi thư đi được.",
            ]),
        ]),
        Chapter(title: "Tự động hoá", symbol: "point.3.connected.trianglepath.dotted", topics: [
            Topic(id: "automations", name: "Tự động hoá", question: "Tự tạo luồng Khi, Nếu, Thì", tip: "Nằm ở Cài đặt, mục Tự động hoá. Chọn một mẫu hoặc tả bằng lời, thử rồi mới bật.", note: "Luồng không bao giờ mở khoá cửa, và chỉ nhận khuôn mặt của người đã đồng ý. Camera có thể nhầm, nên đừng để luồng thay người trông trẻ hay chuông báo cháy.", also: "automation flow kich ban quy tac cafe cua hang kho truong hoc webhook luong mau", cover: 1, page: .automations, shots: [
                "Chọn một luồng mẫu. An toàn cho bé nằm đầu danh sách.",
                "Bấm Camera làm được gì để biết khu vực nào dùng được, camera nào cần bật thêm.",
                "Ghép ba phần: Khi có việc gì, Nếu đúng điều kiện, Thì làm gì.",
                "Hoặc viết một câu rồi bấm Dựng luồng. AI ghép giúp, bạn xem lại rồi mới lưu.",
                "Bấm Chạy thử để biết 7 ngày qua luồng sẽ chạy mấy lần. Không ai bị báo.",
                "Bật luồng. Gạt Hiện ở trang Nhà nếu muốn mở nhanh hằng ngày.",
            ]),
            Topic(id: "gadgets", name: "Thiết bị thông minh", question: "Tự bật đèn, còi khi có người", tip: "Camera thấy người thì đèn hoặc còi tự bật, ở cùng nhà hay nhà khác. Khoá cửa không bao giờ tự mở.", note: "Camera không báo lại đèn có sáng thật không. App ghi lệnh bật tắt gần nhất nó đã gửi.", also: "nha thong minh relay ngo ra tu dong", page: .gadgets, shots: [
                "Bấm Tìm trên camera, rồi chọn đây là đèn, còi hay khoá.",
                "Mở một lời nhắc, chọn thiết bị ở ô Bật thêm.",
                "Camera thấy người, đèn bật rồi tự tắt.",
            ]),
            Topic(id: "dim", name: "Độ sáng", question: "Chỉnh đèn sáng hay mờ", tip: "Đèn chỉnh được độ sáng thì có thanh trượt ngay dưới công tắc. Thả tay thì app gửi lệnh.", note: "Chỉ đèn ở cổng thiết bị chỉnh được, đèn nối vào camera thì không. Lời nhắc bật đèn ở mức của lần trước. Số phần trăm là số đèn báo về, có thể chậm vài giây. Mới thử với thiết bị giả lập, chưa thử với đèn thật.", also: "den mo dimmer dim brightness", page: .homes, shots: [
                "Ở Địa điểm, kéo thanh Độ sáng rồi thả tay. Đèn đang tắt thì bật luôn.",
                "Trong Tự động hoá, chọn Điều khiển thiết bị, rồi chọn đèn và Độ sáng.",
                "Ví dụ cửa mở ban đêm: đèn chỉ sáng mờ rồi tự tắt.",
            ]),
            Topic(id: "curtain", name: "Rèm", question: "Mở, đóng rèm", tip: "Bấm Mở, Dừng, Đóng, hoặc kéo thanh Độ mở. Cửa gara, cổng, cửa ra vào, cửa sổ và mái che thì app chỉ cho xem.", note: "Thiết bị tự nhận là rèm thì thêm được ngay. Thiết bị không nói rõ, như một số động cơ Tuya hoặc Shelly, Tasmota tên không có chữ rèm hay mành, chỉ thêm được sau khi bạn xác nhận. Bộ điều khiển cửa cuốn cũng có thể tự nhận là rèm, nên hãy xem đúng thiết bị trước khi thêm. Nút Dừng chỉ có khi thiết bị hỗ trợ. Lời nhắc không mở đóng rèm. Ứng dụng iPhone bản cũ chỉ mở được rèm. Mới thử với thiết bị giả lập, chưa thử với rèm thật.", also: "rem man curtain blind shade cuon", page: .homes, shots: [
                "Ở Cổng thiết bị, bấm Thêm bên cạnh rèm.",
                "Thiết bị không nói rõ nó là gì thì đánh dấu đây là rèm, rồi bấm Thêm.",
                "Ở Địa điểm, bấm Mở, Dừng hoặc Đóng, hoặc kéo thanh Độ mở.",
                "Trong Tự động hoá, chọn rèm, rồi chọn mở hết, đóng hay mở một phần.",
            ]),
            Topic(id: "gateway", name: "Cổng thiết bị", question: "Nối cảm biến cửa, rò nước, khói", tip: "Thiết bị của nhiều hãng nối vào một chỗ, ngay trong mạng nhà, rồi dùng chung trong Tự động hoá.", note: "Thiết bị Zigbee cần thêm một USB Zigbee, xem chủ đề Zigbee. Thiết bị Matter ghép bằng mã, xem chủ đề Matter. Đồng hồ điện và máy móc nói Modbus thì thêm ở Quản trị. Shelly đời đầu và khoá cửa thì chưa nối được. Đừng dùng cảm biến khói qua app để thay chuông báo cháy.", also: "gateway mqtt zigbee zigbee2mqtt shelly tasmota sonoff aqara cam bien cua ro nuoc khoi nhiet do o cam thong minh nha thong minh", cover: 1, page: .gadgets, shots: [
                "Vào Thiết bị thông minh, gạt bật Cổng thiết bị cho nhà cần dùng.",
                "Shelly và Tasmota: bấm Tìm trong mạng, rồi bấm Nối. App tự cài phần còn lại.",
                "Đã có Zigbee2MQTT riêng: bấm Nối thiết bị khác, chép ba dòng sang phần MQTT ở đó.",
                "Thiết bị hiện ra với số đang đo. Bấm Thêm để dùng.",
                "Trong Tự động hoá, chọn Cảm biến báo ở ô Khi. Cửa mở ban đêm thì đèn sáng và bạn nhận tin.",
            ]),
            Topic(id: "matter", name: "Matter", question: "Ghép thiết bị Matter", tip: "Ổ cắm, đèn, cảm biến có biểu tượng Matter ghép được bằng mã 11 số. App nói chuyện thẳng với thiết bị trong mạng nhà, không qua máy chủ của hãng.", note: "Thiết bị mới mua phải vào mạng nhà bằng app của hãng, Apple Home hoặc Google Home trước, vì app này không dùng Bluetooth. Thiết bị Thread cần một bộ định tuyến Thread, như HomePod hoặc Nest Hub. App chưa kiểm tra chứng nhận của hãng, nên chỉ ghép thiết bị bạn đang cầm trong tay. Khoá cửa Matter thì không điều khiển được ở đây.", also: "matter thread apple home homekit google home alexa smartthings aqara ikea eve tapo hue cau noi bridge ma ghep noi chia se pairing code multi admin", page: .gadgets, shots: [
                "Trong app đang dùng thiết bị, chọn chia sẻ hoặc bật chế độ ghép nối. App đó cho một mã 11 số.",
                "Ở Cổng thiết bị, bấm Ghép thiết bị Matter.",
                "Nhập mã rồi bấm Ghép. App tự tìm đúng thiết bị trong mạng nhà.",
                "Thiết bị hiện ra trong giây lát. Bấm Thêm và đặt tên để dùng trong Tự động hoá.",
                "Ghép một cầu nối, như Hue hay Aqara, thì mọi cảm biến và đèn phía sau cùng hiện ra.",
                "Thiết bị vẫn dùng được trong app cũ. Gỡ ở đây không ảnh hưởng tới các app khác.",
            ]),
            Topic(id: "zigbee", name: "Zigbee", question: "Ghép cảm biến Zigbee", tip: "Cắm một USB Zigbee vào máy chủ, app tự nhận ra. Cảm biến cửa, rò nước, ổ cắm của nhiều hãng ghép được ngay trong app.", note: "Chỉ dùng được USB cắm vào máy chủ, chưa dùng được ở nhà có Spoke. Khoá cửa Zigbee chưa điều khiển được. Trên Buddy OS chỉ dùng được USB chip Silicon Labs, mới chỉ thử với thiết bị giả lập, và danh sách ghép nằm trong bản sao lưu. Trên Docker danh sách ghép không nằm trong bản sao lưu, đổi máy chủ hoặc đổi USB thì phải ghép lại. Nếu Hub chính và Hub phụ mất liên lạc mà mỗi máy đều có USB Zigbee thì cả hai có thể cùng chạy mạng Zigbee, cho tới khi Hub chính cũ thấy lại mạng nhà, tự thành Hub phụ và tắt Zigbee của nó.", also: "usb zigbee dongle sonoff aqara ikea tuya smlight conbee zigbee2mqtt cap doi pairing", page: .gadgets, shots: [
                "Cắm USB Zigbee vào máy chủ. Dùng dây nối dài thì sóng tốt hơn.",
                "App nhận ra USB. Bấm Bật và dùng, rồi chờ app chuẩn bị.",
                "Bấm Ghép thiết bị, rồi giữ nút ghép trên cảm biến tới khi đèn nháy.",
                "Thiết bị mới hiện ra. Bấm Thêm và đặt tên để dùng trong Tự động hoá.",
                "Thiết bị xa quá thì đặt một ổ cắm Zigbee ở giữa để chuyển tiếp sóng.",
                "Không dùng nữa thì bấm nút thùng rác để gỡ thiết bị khỏi mạng Zigbee.",
            ]),
            Topic(id: "rules", name: "Quy tắc", question: "Đặt quy tắc cho nhiều nhà", tip: "Đặt một lần cho mọi nhà từ xa. Nhà nào cần khác thì đặt riêng.", also: "hub spoke nha tu xa chi nhanh cua hang", page: .rules, shots: [
                "Quy tắc chung áp cho mọi nhà, kể cả nhà thêm sau.",
                "Mở tên một nhà để đặt riêng cho nhà đó.",
                "Cả nhà mất kết nối thì gia đình nhận một thông báo, không phải mỗi camera một cái.",
            ]),
            Topic(id: "alone", name: "Khi mất mạng", question: "Nhà tự chạy khi mất mạng", tip: "Spoke ở đó tự nghe camera, giữ sự kiện và bật đèn, còi. Có mạng lại thì gửi bù về đây.", note: "Khoảng nửa phút đầu sau khi mất mạng có thể bị bỏ sót. Spoke không gửi thông báo khi chưa có mạng. Luồng cần AI, khuôn mặt, tên người hoặc An toàn cho bé phải chờ có mạng, camera chỉ có RTSP hoặc qua đám mây cũng vậy. Spoke tự nhận ra người chỉ biết có người hay không, không nhận mặt hay tên. Nó có thể sót người rất xa hoặc bị che, và đôi khi tưởng con vật là người. Spoke chạy Windows hoặc máy 32-bit chưa làm được. Phần này chưa được thử trên Raspberry Pi thật.", also: "offline mat ket noi mat dien tu chay spoke hub cup dien rut mang nhan ra nguoi chuyen dong motion", page: .rules, shots: [
                "Vào Quy tắc, bật Spoke tự làm việc rồi lưu.",
                "Mạng về Hub bị đứt: camera thấy người, Spoke vẫn bật đèn và còi ở đó.",
                "Camera chỉ báo chuyển động thì Spoke tự xem ảnh. Thấy người là làm như camera báo người.",
                "Mất điện giữa chừng cũng không mất sự kiện đã ghi. Có điện lại, Spoke tắt còi đúng hẹn và làm tiếp.",
                "Có mạng lại, sự kiện và ảnh hiện về đúng giờ của chúng, kèm chữ Gửi bù.",
                "Luồng nào chạy được lúc đó thì ghi rõ dưới tên.",
            ]),
            Topic(id: "children", name: "An toàn cho bé", question: "An toàn cho bé báo những gì", tip: "App báo khi bé tới khu vực cần tránh, đi cùng người lạ, rời phòng trong giờ ngủ hoặc lâu không thấy. Không thay người trông bé.", note: "Camera có góc khuất và AI có thể nhầm. Không thấy bé thì app nói không biết, không nói là an toàn.", also: "tre em con nho child safety nguoi la ra ngoai cua di lac", cover: 2, page: .children, shots: [
                "Quản trị viên bấm Thêm bé, tả bé vài chữ. Phần này không so khuôn mặt.",
                "Chọn camera, và nơi nào là khu vực cần tránh.",
                "Bé tới khu vực cần tránh một mình: cả nhà nhận thông báo.",
                "Người app chưa nhận ra bế, dắt hoặc ở cạnh bé: app báo ngay.",
                "Bật báo giờ ngủ: bé ra khỏi phòng trong giờ đó thì app báo.",
                "Bật báo lâu không thấy: quá thời gian đó mà chưa camera nào thấy bé thì app nhắc.",
            ]),
            Topic(id: "child-people", name: "Người quen của bé", question: "Chỉ cho app ai là người nhà", tip: "App nhận người theo quần áo trong ngày. Mỗi ngày bấm tên một lần khi họ ở cạnh bé.", note: "Bấm tên rồi thì cảnh báo người lạ của lần đó tự tắt. Sang ngày mới, app cần nhìn lại quần áo mới.", also: "an toan cho be nguoi la ba me ong ba giup viec", page: .child, shots: [
                "Ở An toàn cho bé, mở lần thấy có người ở cạnh.",
                "Bấm tên của người đó.",
                "Tới hết ngày, app biết bé đang ở cùng người nhà.",
            ]),
            Topic(id: "child-flows", name: "Mẫu cho bé", question: "Tạo luồng cho bé khi không bật An toàn cho bé", tip: "Chọn bé từ người đã đặt tên, rồi cho app nhớ khuôn mặt bé. Luồng chỉ báo trong giờ và ngày bạn chọn.", note: "App chỉ nhận ra bé khi thấy rõ mặt. Bé quay lưng, ở xa hoặc trong phòng tối thì app có thể bỏ sót. Giáo viên hay khách chưa được nhớ khuôn mặt cũng tính là chưa nhận ra. Bé đang ở đâu và Hành trình trong ngày vẫn cần An toàn cho bé, vì app phải nhìn camera liên tục bằng dịch vụ AI.", also: "be di hoc ca ngay bao nham false alarm mau tu dong hoa khong can bat child template school", cover: 1, page: .automations, shots: [
                "Bấm Dùng mẫu này rồi chọn bé. Chưa có tên thì thêm ngay tại đó.",
                "Bấm Nhớ khuôn mặt. Bố mẹ đánh dấu đồng ý, chụp 3 ảnh. Khuôn mặt chỉ nằm trên máy chủ của bạn.",
                "Chọn giờ và ngày. Ngoài lúc đó app không báo, nên bé đi học cả ngày không sao.",
                "Bấm Chạy thử để xem 7 ngày qua luồng sẽ báo mấy lần, rồi Lưu và bật.",
            ]),
            Topic(id: "way-home", name: "Bé đi học về", question: "Báo khi bé được đưa về nhà", tip: "Trong khung giờ bạn đặt, app báo bé đã về cùng ai, hoặc hết giờ mà chưa thấy bé. Hôm nào bạn tự đón thì bấm Bỏ qua.", note: "Camera có thể bỏ sót hoặc nhầm. App cần nhớ khuôn mặt của bé, trừ khi đã bật An toàn cho bé. Người đưa bé chưa được nhớ khuôn mặt thì hiện là chưa nhận ra. Chưa thấy bé về thì hãy gọi điện, đừng chỉ dựa vào app.", also: "don con di hoc ve co giao truong bo qua nghi phep skip school pickup", cover: 1, page: .automations, shots: [
                "Trong Cài đặt, Tự động hoá, chọn mẫu Bé đi học về, chọn bé, rồi đặt giờ, ngày và camera ở cửa.",
                "Camera thấy bé: điện thoại báo bé đã về, và ai đi cùng.",
                "Hết giờ mà chưa thấy bé, app báo ngay. Camera mất tín hiệu thì app nói là không biết.",
                "Bé về rồi mà app không nhận ra: mở Lịch sử, bấm Xem app đã thấy gì, rồi bấm Đây là bé.",
                "Người đưa nghỉ, ba mẹ tự đón: bấm Bỏ qua hôm nay, hoặc chọn ngày giờ khác. Hết hạn thì tự chạy lại.",
            ]),
            Topic(id: "rhythm", name: "Hoạt động thường nhật", question: "Hoạt động thường nhật cho người thân biết gì", tip: "Người thân biết nhà đã bắt đầu ngày mới hay chưa, không thấy hình. Dùng được cho nhà này và nhà từ xa. Chỉ người sống ở đó bật được.", note: "Đây không phải báo động hay thiết bị y tế. Khi lo lắng, hãy gọi điện.", also: "ba me ong ba yen tam binh an", page: .rhythm, shots: [
                "Người sống ở đó tự bật trên tài khoản của mình, chọn camera. Người được xem chọn sau cũng được.",
                "App cần 7 ngày để biết giờ thường lệ của nhà.",
                "Người thân thấy một dòng chữ. Camera không nhìn rõ thì app nói không biết.",
            ]),
            Topic(id: "weather", question: "Thời tiết hôm nay", tip: "Nằm ở Cài đặt, mục Tự động hoá. Nhắc cất đồ khi mưa, cho biết chỗ nào có nắng lúc nào, và làm khối Khi cho luồng.", note: "Đây không phải dự báo. App chỉ xem mưa khi có đồ đang phơi, và có thể nhầm. Khi nhiều mây, app nói chưa chắc thay vì đoán. Nắng tới hoặc hết thì luồng chạy chậm khoảng 10 phút.", also: "mua nang phoi do troi mua automation", steps: false, page: .weather, shots: [
                "Mưa: nhắc khi có vẻ đang mưa mà đồ còn phơi. Cần dịch vụ AI.",
                "Nắng: quản trị viên khoanh tối đa 3 vùng trên camera đứng yên.",
                "Sau ít nhất 3 ngày nắng, app biết chỗ đó thường có nắng lúc nào.",
                "Trong luồng, chọn khối Nắng mưa ở ô Khi: mưa mà đồ còn phơi, bắt đầu có nắng, hoặc hết nắng.",
            ]),
            Topic(id: "assistant", name: "Trợ lý nhà", question: "Trợ lý nhà nhìn thấy gì", tip: "Hỏi về nhà bằng lời thường. AI trả lời từ một ảnh camera vừa chụp.", note: "AI có thể nhầm. Đừng dùng thay cho báo động.", also: "ai claude hoi nha api key", page: .ai, shots: [
                "Hỏi như nói chuyện.",
                "Máy chủ chụp một ảnh và gửi tới dịch vụ AI mà quản trị viên đã chọn.",
                "Bạn nhận câu trả lời.",
            ]),
            Topic(id: "counter", name: "Màn hình quầy", question: "Báo món quen ra quầy", tip: "Mở trang này trên máy tính bảng ở quầy. Khách quen đọc mã 6 số là hiện món quen.", note: "Muốn camera tự nhận ra khách thì khách phải đồng ý thêm. Chỉ lưu khách đã đồng ý, và xoá ngay khi họ yêu cầu.", also: "khach quen thanh vien cafe ma hoi vien counter regular", page: .counter, shots: [
                "Thêm khách quen: tên gọi, món quen, và hỏi khách có đồng ý lưu không.",
                "Khách tới, đọc mã 6 số. Bạn gõ mã, hoặc bấm Đã tới cạnh tên khách.",
                "Món quen hiện lên quầy. Pha xong bấm Xong.",
            ]),
            Topic(id: "faces", name: "Nhận khách quen bằng khuôn mặt", question: "Camera tự nhận ra khách quen", tip: "Chỉ nhận khách đã đồng ý. App giữ dãy số mô tả khuôn mặt, không giữ ảnh, và không gửi đi đâu.", note: "App có thể nhầm người giống nhau, nên hãy gọi tên khách để hỏi lại. Không nhận ra khi mặt nhỏ, tối, quay đi hoặc đeo khẩu trang. Đừng dùng cho trẻ em, và đừng dùng để mở cửa hay thanh toán. Bản sao lưu cũ vẫn còn khách đã xoá cho tới khi bản đó hết hạn.", also: "khuon mat nhan dien face recognition khach quen quay cafe dong y", page: .counter, shots: [
                "Ở tên khách, bấm Khuôn mặt. Hỏi khách, họ đồng ý thì mới đánh dấu.",
                "Chụp 3 ảnh: nhìn thẳng, hơi nghiêng trái, hơi nghiêng phải. Chụp xong app bỏ ảnh đi.",
                "Quản trị viên chọn camera ở quầy trong luồng Khách quen tới quầy.",
                "Khách bước tới, nhìn về phía camera. Món quen hiện lên quầy.",
            ]),
        ]),
        Chapter(title: "Tài khoản", symbol: "person.2", topics: [
            Topic(id: "roles", name: "Vai trò", question: "Ba vai trò khác nhau ra sao", tip: "Người xem chỉ xem. Người vận hành điều khiển camera. Quản trị viên làm được mọi việc.", also: "phan quyen admin", steps: false, shots: [
                "Người xem: xem camera, sự kiện và nhận việc khi có cảnh báo.",
                "Người vận hành: thêm quay camera, chỉnh hình, đặt tên và hỏi Trợ lý nhà.",
                "Quản trị viên: thêm camera, bản đồ, lời nhắc và người dùng.",
            ]),
            Topic(id: "access", question: "Chỉ cho một người xem vài camera", tip: "Chọn khu vực hoặc từng camera mà mỗi người được xem.", also: "phan quyen gioi han", cover: 2, page: .users, shots: [
                "Dưới tên người đó, bấm Được xem.",
                "Chọn cả khu vực hoặc từng camera.",
                "Máy chủ chặn hẳn phần còn lại, không chỉ ẩn đi.",
            ]),
            Topic(id: "watching", name: "Đang đăng nhập", question: "Ai đang xem camera nào", tip: "Quản trị viên thấy ai đang đăng nhập, đang xem gì và lịch sử 90 ngày.", note: "Không ghi mật khẩu, mã, khoá hay câu hỏi gửi Trợ lý nhà. Xoá một người thì lịch sử của họ cũng bị xoá.", also: "lich su hoat dong nhat ky", steps: false, page: .activity, shots: [
                "Ai đang đăng nhập và đang xem camera nào.",
                "Lịch sử đăng nhập, xem camera và thay đổi trong 90 ngày.",
            ]),
            Topic(id: "signin", question: "Bật đăng nhập Google hoặc Microsoft", tip: "Tạo một mã ở Google hoặc Microsoft, dán vào app, rồi đăng nhập thử.", note: "Đăng nhập thử không được thì cài đặt cũ vẫn giữ nguyên.", also: "entra id oauth client secret redirect uri azure", page: .signin, shots: [
                "Sao chép địa chỉ trong app, rồi mở trang của Google hoặc Microsoft bằng nút có sẵn.",
                "Dán địa chỉ vào đó, lấy Client ID và Client secret.",
                "Dán vào app và bấm Đăng nhập thử và lưu.",
            ]),
            Topic(id: "passkey", name: "Passkey", question: "Đăng nhập bằng khuôn mặt hoặc vân tay", tip: "Passkey thay cả hai bước đăng nhập bằng khuôn mặt, vân tay hoặc mã PIN của máy.", note: "Muốn mở nhanh app này, bật Mở khoá bằng Face ID ở Cài đặt, Tài khoản. Khuôn mặt và vân tay không rời khỏi máy.", also: "mat khau face id windows hello", cover: 1, page: .account, shots: [
                "Trên trang web, mở Cài đặt, Tài khoản rồi bấm Thêm passkey.",
                "Lần sau, nhìn vào máy hoặc chạm vân tay là vào.",
            ]),
            Topic(id: "lost-phone", question: "Mất điện thoại tạo mã đăng nhập", tip: "Quản trị viên đặt lại mã, rồi bạn quét mã QR mới.", also: "quen mat khau password otp ung dung xac thuc", page: .users, shots: [
                "Nhờ quản trị viên mở Cài đặt, Người dùng.",
                "Ở dòng của bạn, bấm nút ba chấm, chọn Đặt lại mã đăng nhập.",
                "Đăng nhập lại và quét mã QR mới. Passkey cũ cũng bị xoá, hãy thêm lại.",
            ]),
            Topic(id: "personal", question: "Đổi giao diện và sắp xếp màn hình", tip: "Chọn sáng tối, màu và logo, rồi xếp các mục theo ý bạn.", note: "Mỗi người một kiểu, giống nhau trên mọi thiết bị của người đó.", also: "mau logo ngon ngu nen toi an hien", steps: false, page: .order, shots: [
                "Mục Giao diện: ngôn ngữ, sáng tối, logo, cỡ ô camera và màu.",
                "Mục Sắp xếp: kéo để đổi thứ tự, gạt công tắc để ẩn.",
            ]),
        ]),
        Chapter(title: "Máy chủ", symbol: "server.rack", topics: [
            Topic(id: "update", name: "Phiên bản", question: "Cập nhật Buddy Vision", tip: "Mỗi bản có một số và ghi chú phát hành. Một nút tải và cài bản mới, bản mới không chạy thì máy chủ tự quay lại bản cũ.", note: "Lúc khởi động lại, app mất kết nối khoảng một phút là bình thường. Dữ liệu được sao lưu trước mỗi lần cập nhật. Số giữa tăng khi có tính năng mới, số cuối tăng khi chỉ sửa và cải thiện.", also: "phien ban moi nang cap may chu ghi chu phat hanh release notes so phien ban co gi moi", page: .update, shots: [
                "Lần đầu, chép lệnh trong mục Cập nhật và dán vào máy chủ. Chỉ làm một lần.",
                "Đọc ghi chú để biết bản mới có gì. Bấm vào một số để xem bản đó.",
                "Từ đó, có bản mới thì bấm Cập nhật.",
                "Ba vạch cho biết máy chủ đang làm tới bước nào. Xong thì trang tự hiện phiên bản mới.",
                "Máy chủ sao lưu, cài, rồi tự kiểm tra. Có trục trặc thì quay lại bản cũ.",
                "Có Hub phụ thì bản mới chạy thử ở đó trước, rồi hai máy đổi vai. Bản mới hỏng thì máy cũ chạy tiếp.",
            ]),
            Topic(id: "backup", name: "Sao lưu", question: "Sao lưu và khôi phục", tip: "Máy chủ tự sao lưu theo lịch bạn chọn. Hãy gửi thêm lên cloud, phòng khi máy chủ hỏng.", note: "Bản sao lưu không có hình quay từ camera và ảnh của sự kiện.", also: "lich gio hang tuan so ban giu mat du lieu backup restore chuyen may chu o dia hong", page: .backup, shots: [
                "Mỗi đêm có một bản mới, giữ 7 bản gần nhất. Đổi lịch và số bản ở mục Đổi lịch và số bản giữ lại.",
                "Tải một bản về máy tính hoặc điện thoại, có mật khẩu của riêng bạn.",
                "Bấm Khôi phục ở bản muốn quay về. Mọi người đăng nhập lại sau đó.",
            ]),
            Topic(id: "cloud", name: "Sao lưu trên cloud", question: "Tự gửi bản sao lưu lên Google Drive, OneDrive", tip: "Máy chủ hỏng hẳn vẫn khôi phục được. Cần nhớ mật khẩu của bản sao.", note: "Bản sao được mã hoá trước khi rời máy chủ. Google hay Microsoft không đọc được.", also: "google drive onedrive s3 r2 backblaze cloud dam may may chu hong raspberry thay may moi", page: .backup, shots: [
                "Bấm Kết nối ngay ở nơi bạn muốn lưu, rồi cho phép ở trang của họ.",
                "Đặt mật khẩu và ghi lại ở nơi khác. Quên thì không ai mở được.",
                "Theo lịch, máy chủ gửi bản mới lên. Không gửi được thì quản trị viên nhận thông báo.",
                "Máy chủ hỏng? Cài máy mới, kết nối lại cùng tài khoản, bấm Khôi phục và nhập mật khẩu.",
            ]),
            Topic(id: "problems", name: "Nhật ký lỗi", question: "App bị lỗi, gửi gì để nhờ sửa", tip: "Mở Nhật ký lỗi, bấm Sao chép để gửi đi, rồi dán cho người sửa app.", note: "Bản sao chép đã che mật khẩu, địa chỉ, tên người và tên camera.", also: "log loi hong su co bao loi", page: .problems, shots: [
                "Lỗi gần đây nằm ở Nhật ký lỗi, lỗi giống nhau được gộp lại.",
                "Bấm Sao chép để gửi đi. Thông tin riêng đã được che.",
            ]),
        ]),
    ]

    /// What needs no page in Trợ giúp: a title, words, and a topic that says more.
    static let tips: [String: (LocalizedStringResource, LocalizedStringResource, String?)] = [
        "recent": ("Vừa xảy ra", "Những lần camera thấy người, xe hoặc chuyển động gần đây. Bấm vào để xem ảnh.", "no-events"),
        "seen": ("Sự kiện", "Những lần camera thấy người, xe hoặc chuyển động gần đây. Bấm vào để xem ảnh.", "no-events"),
        "cameras": ("Camera", "Bấm một camera để xem trực tiếp. Đổi thứ tự ở Cài đặt, Sắp xếp.", "camera-lost"),
        "pad": ("Quay quét", "Giữ nút để quay hoặc phóng, thả ra là dừng.", "advanced"),
        "info": ("Thông tin", "Mẫu và số máy cần khi tìm firmware hoặc hỏi hãng.", "firmware"),
        "tabs": ("Thanh điều hướng", "Mục đầu tiên mở ra khi bạn vào ứng dụng.", "personal"),
        "sort": ("Thứ tự camera", "Dùng cho trang Nhà, trang Camera và mọi danh sách camera.", "personal"),
        "account": ("Hồ sơ", "Vai trò quyết định bạn làm được gì. Quản trị viên đổi vai trò ở mục Người dùng.", "roles"),
        "key": ("Dịch vụ AI", "API key là mã của dịch vụ AI, dùng để tính phí. Có key thì Trợ lý nhà mới chạy.", "assistant"),
        "domain": ("Tên miền", "Nhà mạng hay đổi IP. Bật mục này để tên miền luôn trỏ về nhà.", nil),
        "diagnosis": ("Chẩn đoán bằng Claude", "Cho Claude đọc số liệu của app để tìm lỗi. Claude chỉ đọc, không đổi được gì.", nil),
        "past": ("Lịch sử hoạt động", "Ai đã đăng nhập, xem camera hoặc đổi cài đặt trong 90 ngày.", "watching"),
        "pins": ("Camera trên bản đồ", "Chọn camera, rồi đặt vào mô hình và xoay theo hướng nhìn thật.", nil),
    ]

    private static let options: [(String, LocalizedStringResource)] = [
        (#"WideDynamicRange\.Mode$"#, "Thấy rõ cả chỗ tối lẫn chỗ nắng. Hợp với cửa ra vào."),
        (#"BacklightCompensation\.Mode$"#, "Làm sáng người hoặc vật đứng trước nguồn sáng mạnh."),
        (#"Exposure\.Mode$"#, "Lượng ánh sáng vào hình. Nên để tự động."),
        (#"WhiteBalance\.Mode$"#, "Giữ màu trắng không bị ngả vàng hoặc xanh. Nên để tự động."),
        (#"IrCutFilter$"#, "Ban ngày có màu. Ban đêm dùng hồng ngoại, hình đen trắng. Nên để tự động."),
        (#"ColorSaturation$"#, "Màu đậm hay nhạt. Về 0 là hình đen trắng."),
        (#"/Resolution$"#, "Càng lớn càng rõ, nhưng tốn mạng và thẻ nhớ hơn."),
        (#"FrameRateLimit$"#, "Càng cao càng mượt và càng tốn mạng. Nhà ở chỉ cần 15."),
        (#"BitrateLimit$"#, "Lượng dữ liệu mỗi giây. Cao thì nét hơn, thấp thì nhẹ mạng."),
        (#"GovLength$"#, "Số nhỏ thì mở hình nhanh hơn nhưng tốn mạng hơn."),
        (#"/Quality$"#, "Càng cao càng nét, và thẻ nhớ càng mau đầy."),
        (#"^relay/"#, "Chỗ nối còi, đèn hoặc cổng điện vào camera. Bật là có tác dụng ngay."),
        (#"^system/ntp$"#, "Camera tự lấy giờ đúng, để bản ghi và sự kiện không lệch giờ."),
        (#"^ptz/set-home$"#, "Lưu hướng đang nhìn, để sau này camera quay về đó."),
        (#"LineDetection"#, "Báo khi có ai đi qua một đường bạn vẽ trong trang của camera."),
        (#"FieldDetection"#, "Báo khi có ai vào và ở lại trong vùng bạn vẽ trong trang của camera."),
        (#"/targetType$"#, "Bỏ qua cây lay, mưa và ánh đèn. Chỉ báo khi camera nhận ra đúng loại đã chọn."),
        (#"SceneChangeDetection"#, "Báo khi ai đó che hoặc xoay camera."),
        (#"powerLineFrequencyMode$"#, "Chọn 50 Hz ở Việt Nam để hình không nhấp nháy dưới đèn."),
        (#"(NoiseReduce/mode|noiseReduce.*mode)$"#, "Bớt hạt trên hình lúc tối. Mức cao có thể làm hình hơi mờ."),
        (#"supplementLightMode$"#, "Đèn trắng cho hình có màu ban đêm. Hồng ngoại thì kín đáo hơn."),
        (#"(?i)^(dahua|imou|tapo)/.*(Human|People|Person)"#, "Báo riêng khi thấy người, bớt báo nhầm vì cây lay hay ánh đèn. Trên một số camera phải bật cả Phát hiện chuyển động."),
        (#"SmartMotionDetect\[0\]\.Enable$"#, "Công tắc chung cho nhận diện người và xe."),
        (#"LeLensMask|lens_mask$"#, "Che ống kính để không ai xem được, kể cả bạn."),
    ]
}
