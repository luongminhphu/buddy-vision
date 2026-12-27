import SwiftUI

/// Opens one answer where the problem shows.
struct HelpLink: View {
    enum About: String { case events = "Camera không báo sự kiện", offline = "Camera báo không kết nối được", recordings = "Không có bản ghi", alerts = "Không nhận được thông báo"
        case monitor = "Giám sát tình trạng và băng thông camera", firmware = "Nâng cấp firmware camera", unifi = "UniFi không kết nối được", abroad = "Biết camera gửi dữ liệu tới nước nào", mailbox = "Thiết lập hộp thư gửi", rewind = "Xem lại và Rewind khác nhau thế nào", advanced = "Các tuỳ chọn Nâng cao nghĩa là gì" }

    private let topic: HelpView.Topic?
    @State private var open = false

    init(_ about: About) { topic = HelpView.groups.flatMap(\.1).first { $0.id == about.rawValue } }

    var body: some View {
        if let topic {
            Button { open = true } label: { Label { Text(topic.question) } icon: { Image(systemName: "questionmark.circle") } }.frame(minHeight: 44)
                .sheet(isPresented: $open) {
                    NavigationStack {
                        ScrollView {
                            VStack(alignment: .leading, spacing: 12) {
                                Text(topic.question).font(.title2.bold()).accessibilityAddTraits(.isHeader)
                                Text(topic.answer)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading).padding()
                        }
                        .background(Color.page)
                        .toolbar { Button("Xong") { open = false } }
                    }
                    .presentationDetents([.medium, .large])
                }
        }
    }
}

/// Answers to common questions, with a search over questions and answers.
struct HelpView: View {
    struct Topic: Identifiable {
        var question: LocalizedStringResource
        var answer: LocalizedStringResource
        var id: String { question.key }
    }

    @State private var search = ""

    static let groups: [(LocalizedStringResource, [Topic])] = [
        ("Bắt đầu với camera", [
            Topic(question: "Thêm camera của hãng khác nhau", answer: "Vào Camera, bấm dấu cộng. Buddy Vision tự tìm camera trong mạng. Mở Hướng dẫn theo hãng để biết cần bật gì trên từng camera."),
            Topic(question: "ONVIF là gì", answer: "Là tiếng nói chung của camera nhiều hãng. Nhờ nó, Buddy Vision xem, quay và nhận sự kiện từ camera của bạn mà không cần app của từng hãng. Một số camera tắt sẵn ONVIF, cần bật trong phần cài đặt của camera."),
            Topic(question: "Camera báo không kết nối được", answer: "Kiểm tra camera có điện và cùng mạng với máy chủ. Mở camera đó, chọn Quản lý camera rồi Sửa kết nối để kiểm tra địa chỉ và mật khẩu. Muốn iPhone báo khi camera mất kết nối, vào Cài đặt, chọn Thông báo."),
            Topic(question: "Camera không báo sự kiện", answer: "Máy chủ xem được hình nhưng không nhận được tin khi có người. Thường do sai mật khẩu, hoặc tài khoản camera chưa có quyền dùng ONVIF. Mở camera đó, chọn Sửa kết nối. Vài camera không có tính năng này, khi đó bạn vẫn xem trực tiếp được."),
            Topic(question: "UniFi không kết nối được", answer: "Nhập địa chỉ bạn dùng để mở trang UniFi trong mạng nhà, ví dụ 192.168.0.1. Dùng một admin riêng chỉ xem, tạo trong UniFi với Restrict to Local Access Only và không bật xác thực hai lớp. Đăng nhập sai nhiều lần thì UniFi chặn tạm, hãy chờ 15 phút. Sửa xong trong UniFi thì bấm Kiểm tra lại. Nếu số camera nhận ra ít hơn số camera của nhà, camera còn thiếu có thể cắm vào switch không phải của UniFi."),
            Topic(question: "Biết camera gửi dữ liệu tới nước nào", answer: "Router báo cho máy chủ mỗi camera nói chuyện với địa chỉ nào, và máy chủ tra nước của địa chỉ đó ngay trong nhà. Trong Cài đặt, mục Router, bật nhận dữ liệu, rồi làm theo các bước cho hãng router của bạn. Chờ vài phút mà chưa thấy gì thì xem lại địa chỉ nhận và cổng trong router, rồi xem tường lửa của máy chủ. Camera gửi ra nước ngoài chưa chắc là có hại: nhiều hãng đặt máy chủ xem từ xa ở nước khác."),
            Topic(question: "Thiết lập hộp thư gửi", answer: "Hộp thư gửi là địa chỉ mà máy chủ dùng để gửi cảnh báo và mã đăng nhập, khác với địa chỉ nhận. Trong Cài đặt, mục Kênh cảnh báo, chọn dịch vụ thư, nhập địa chỉ email đầy đủ và mật khẩu ứng dụng. Gmail, iCloud và Yahoo không nhận mật khẩu thường ngày. Máy chủ gửi một thư thử, và chỉ lưu khi thư đi được. Chưa thấy thư thì xem cả mục thư rác."),
            Topic(question: "Giám sát tình trạng và băng thông camera", answer: "Trong Cài đặt, Giám sát camera, chỉ quản trị viên mở được. Máy chủ hỏi từng camera khoảng 30 giây một lần, đo thời gian trả lời và lượng hình đang nhận, giữ số liệu 7 ngày. Muốn biết tổng lưu lượng camera gửi và nhận, hãy bật SNMP trên camera (thường ở mục Mạng, Nâng cao trong trang của camera), rồi bấm Thiết lập SNMP. Nhiều camera gia đình không có SNMP. Nhà dùng UniFi thì kết nối ở Cài đặt, mục Router, để biết lưu lượng của mọi camera. Muốn biết camera gửi tới IP và nước nào, cũng ở mục Router, bật nhận dữ liệu NetFlow, IPFIX hoặc sFlow từ router."),
            Topic(question: "Các tuỳ chọn Nâng cao nghĩa là gì", answer: "Chống ngược sáng (WDR) giúp thấy rõ cả chỗ tối lẫn chỗ nắng, hợp với cửa ra vào. Khung hình mỗi giây càng cao thì hình càng mượt nhưng tốn mạng hơn, 15 là đủ cho nhà ở. Chất lượng càng cao thì hình càng nét và thẻ nhớ càng mau đầy. Ngõ ra là chỗ nối còi hoặc cổng điện trên camera. Vị trí gốc là hướng camera quay về. Đổi nhầm thì chọn lại giá trị cũ."),
            Topic(question: "Nâng cấp firmware camera", answer: "Vào Cài đặt, chọn Firmware camera. Camera nào hỏi được hãng thì hiện bản mới ngay. Với camera khác, mở trang của hãng, tải file đúng model, đúng phiên bản phần cứng và đúng vùng bán, rồi bấm Tải file lên. Chỉ quản trị viên nâng cấp được, và phải xác nhận từng camera."),
            Topic(question: "Chia camera theo khu vực", answer: "Quản trị viên vào Camera, bấm Chia khu vực để tạo địa điểm, toà nhà, tầng, phòng hoặc sân vườn, rồi chọn nơi đặt từng camera."),
        ]),
        ("Xem và tìm lại", [
            Topic(question: "Bản đồ nhà hoạt động thế nào", answer: "Quản trị viên quét nhà bằng iPhone có LiDAR, nhập tệp GLB từ ứng dụng quét 3D hoặc nhập kích thước phòng, rồi đặt camera vào mô hình. Vùng màu vàng là nơi camera vừa phát hiện chuyển động. Bấm mũi tên ở góc bản đồ để mở lớn và xoay. Bản đồ cho biết khu vực, không phải vị trí chính xác."),
            Topic(question: "Xem lại hình đã ghi", answer: "Mở một camera rồi bấm Xem lại. Bản ghi nằm trên thẻ nhớ của camera hoặc đầu ghi, nên camera cần có thẻ nhớ và đang bật ghi hình. Kéo trên dòng thời gian để tới lúc cần xem, vạch vàng là lúc có sự kiện."),
            Topic(question: "Xem lại và Rewind khác nhau thế nào", answer: "Xem lại phát hình đã ghi từ lúc bạn chọn. Rewind dùng khi bạn chưa biết việc xảy ra lúc nào: khoanh một chỗ trên hình, ví dụ chỗ để chậu cây, và Rewind tìm lúc chỗ đó thay đổi."),
            Topic(question: "Không có bản ghi", answer: "Camera cần có thẻ nhớ hoặc nối với đầu ghi, và đang bật ghi hình. Kiểm tra trong app hoặc trang cài đặt của hãng xem thẻ còn tốt không. Một số camera không cho app khác đọc bản ghi."),
            Topic(question: "Đặt tên cho người, xe, vật nuôi", answer: "Mở một sự kiện có ảnh rồi bấm Đặt tên. Nếu bật AI gợi ý, lần sau Buddy Vision đoán tên và chờ bạn xác nhận. Người chỉ được so theo quần áo và dáng người, không nhận diện khuôn mặt."),
        ]),
        ("Trợ lý và nhắc việc", [
            Topic(question: "Không nhận được thông báo", answer: "Vào Cài đặt, Thông báo để bật trên từng iPhone, rồi bấm Xem thử thông báo. Nếu không thấy tin thử, hãy kiểm tra iPhone có đang chặn thông báo của Buddy Vision hoặc đang ở chế độ Tập trung không."),
            Topic(question: "Trợ lý nhà nhìn thấy gì", answer: "Khi bạn hỏi, máy chủ chụp một ảnh từ camera và gửi tới dịch vụ AI mà quản trị viên đã chọn. AI có thể nhầm, nên đừng dùng thay cho báo động."),
            Topic(question: "Nhắc cửa, đèn và giao hàng", answer: "Trong Cài đặt, Lời nhắc trong nhà, quản trị viên chọn camera nhìn rõ cửa hoặc đèn rồi đặt thời gian. Khi có cảnh báo, cả nhà đều thấy. Ai bấm Để tôi lo thì người khác biết để khỏi lo nữa."),
            Topic(question: "Gửi cảnh báo vào email, Teams hoặc Discord", answer: "Trong Cài đặt, mục Kênh cảnh báo, quản trị viên nhập địa chỉ nhận rồi gửi thử. Ai đọc được kênh sẽ thấy cảnh báo của mọi camera, nên hãy chọn kênh riêng của nhà."),
            Topic(question: "Thời tiết hôm nay biết những gì", answer: "Đây không phải dự báo. Phần Mưa nhắc khi camera có vẻ thấy mưa mà đồ còn phơi, và cần dịch vụ AI. Phần Nắng không cần AI: quản trị viên vẽ tối đa 3 vùng trên hình của một camera đứng yên, và máy chủ cần ít nhất 3 ngày nắng để học. Khi nhiều mây, Buddy Vision nói chưa chắc thay vì đoán."),
        ]),
        ("Người dùng và đăng nhập", [
            Topic(question: "Ba vai trò khác nhau ra sao", answer: "Người xem xem camera, sự kiện và nhận việc khi có cảnh báo. Người vận hành còn quay camera, chỉnh hình ảnh, đặt tên trong sự kiện và hỏi Trợ lý nhà. Quản trị viên quản lý camera, bản đồ, lời nhắc và người dùng."),
            Topic(question: "Đăng nhập bằng khuôn mặt hoặc vân tay", answer: "Trên iPhone, vào Cài đặt, Tài khoản và bật Mở khoá bằng Face ID để mở nhanh ứng dụng. Để đăng nhập không cần mật khẩu và mã, thêm passkey trên trang web: Cài đặt, Tài khoản, Thêm passkey. Khuôn mặt và vân tay không rời khỏi máy."),
            Topic(question: "Ai đang xem camera nào", answer: "Quản trị viên xem được ở Cài đặt, mục Hoạt động: ai đang đăng nhập, đang xem camera nào, và lịch sử đăng nhập, xem camera, thay đổi của từng người trong 90 ngày. Lịch sử không ghi mật khẩu, mã, khoá hay câu hỏi gửi Trợ lý nhà. Xoá một người thì lịch sử của người đó cũng bị xoá."),
            Topic(question: "Chỉ cho một người xem vài camera", answer: "Trong Cài đặt, Người dùng, bấm Được xem dưới tên người đó. Bạn chọn được cả khu vực hoặc từng camera. Máy chủ chặn thật sự, không chỉ ẩn đi."),
            Topic(question: "Mất điện thoại hoặc ứng dụng tạo mã đăng nhập", answer: "Nhờ quản trị viên vào Cài đặt, Người dùng, bấm dấu ba chấm cạnh tên bạn và chọn Đặt lại mã đăng nhập."),
        ]),
    ]

    private func found(_ topics: [Topic]) -> [Topic] {
        topics.filter { search.isEmpty || String(localized: $0.question).localizedStandardContains(search) || String(localized: $0.answer).localizedStandardContains(search) }
    }

    var body: some View {
        NavigationStack {
            SoftList {
                ForEach(Self.groups, id: \.0.key) { title, topics in
                    let topics = found(topics)
                    if !topics.isEmpty {
                        Section {
                            ForEach(topics) { topic in
                                DisclosureGroup { Text(topic.answer).foregroundStyle(Color.muted) } label: { Text(topic.question).frame(minHeight: 34) }
                            }
                        } header: { Text(title) }
                    }
                }
            }
            .overlay { if Self.groups.allSatisfy({ found($0.1).isEmpty }) { ContentUnavailableView.search(text: search) } }
            .navigationTitle("Trợ giúp")
            .searchable(text: $search, prompt: "Tìm trong trợ giúp")
        }
    }
}
