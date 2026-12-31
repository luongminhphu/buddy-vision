# Quy tắc cho Claude

## Ít thao tác thủ công nhất

Người dùng làm mọi việc bằng nút bấm trong app, trên web và iPhone. Không bắt họ gõ lệnh, sửa `.env`, vào máy chủ, hay chép nhật ký.

**Khi thiết kế một tính năng**, lấy cách đầu tiên làm được:

1. App tự làm, tự phát hiện, tự chọn giá trị mặc định. Người dùng không phải làm gì.
2. Một nút bấm trong app, kết quả hiện ngay tại đó.
3. Một mẫu điền trong *Cài đặt*, có nút thử và báo lỗi bằng lời dễ hiểu. App tự điền phần nó đã biết.
4. Việc bắt buộc làm ở nơi khác, như trang của Google hay router: app mở đúng trang, cho sao chép sẵn giá trị cần dán, rồi tự kiểm tra khi quay lại.

Chỉ cài máy chủ lần đầu, và cứu hộ khi app không mở được, mới được dùng dòng lệnh.

**Trước khi coi là xong**, kiểm tra:

- Cài đặt mới nằm trong app và lưu trong cơ sở dữ liệu. Biến trong `.env` chỉ là giá trị ban đầu, giá trị đặt trong app được ưu tiên. Ngoại lệ là thứ máy chủ cần trước khi mở được app, như `BV_SECRET_KEY` và `BV_DATABASE_URL`.
- Cập nhật phiên bản không cần thêm bước nào: cơ sở dữ liệu tự chuyển đổi, `.env` cũ vẫn chạy.
- Lỗi hiện trong app kèm nguyên nhân và nút sửa hoặc thử lại, không bảo người dùng đi xem nhật ký.
- Không hỏi lại điều app đã biết hoặc tự tìm được.
- Nếu vẫn còn một bước thủ công, nói rõ với người dùng bước đó là gì, vì sao chưa bỏ được, và đề xuất cách đưa vào app.

**Không đánh đổi an toàn để bớt thao tác.** App có thể đang mở ra Internet:

- Vẫn hỏi xác nhận trước việc không hoàn tác được hoặc làm gián đoạn camera: xoá dữ liệu, khôi phục bản sao lưu, nâng firmware, khởi động lại.
- Việc quản trị chỉ dành cho quản trị viên và được máy chủ kiểm tra, không chỉ ẩn nút.
- Không đưa ô gõ lệnh tuỳ ý vào app, không cho container máy chủ chạm vào Docker socket.
- Khoá và mật khẩu nhập trong app được mã hoá khi lưu và không bao giờ hiện lại.

**Khi làm việc với người dùng**, Claude tự chạy, tự kiểm tra và tự sửa mọi thứ làm được từ phía mình. Chỉ nhờ họ khi không còn cách nào khác, gộp lại thành một lần nhờ, kèm đúng một việc phải bấm hoặc một lệnh để dán.

## Phần cứng và công nghệ mới có driver riêng, đường đi ngắn nhất

Thêm một tính năng, một loại phần cứng hoặc một công nghệ mới thì viết bộ driver giao tiếp tương ứng trong cùng lần làm, tối ưu sát nhất với nhu cầu trao đổi, tích hợp và xử lý của app.

- **Nói thẳng**: driver nói trực tiếp giao thức của thiết bị hoặc thư viện. Không đi qua dịch vụ, tiến trình hay container đứng giữa nếu có thể nối thẳng.
- **Vừa đủ**: chỉ làm những lệnh và dữ liệu app dùng tới, không bọc cả bộ công cụ của hãng.
- **Ít bước nhất**: dữ liệu đi một lần từ nguồn tới nơi dùng. Bỏ các lần chép, đổi định dạng, giải mã, nén lại và hỏi lặp mà kết quả không cần. Việc nặng chỉ chạy khi có người hoặc tính năng đang cần nó.
- **Một giao diện chung**: phần còn lại của app chỉ biết việc cần làm, như "tìm người" hay "xoay camera", không biết hãng nào. Thêm loại mới là thêm một driver, không sửa nơi gọi.
- **Hỏng riêng**: driver lỗi, treo hoặc bị rút ra thì app vẫn chạy, báo rõ trong app, và dùng đường dự phòng nếu có.
- **Có số đo**: đo độ trễ, CPU và bộ nhớ trước và sau. Lớp trung gian nào không chứng minh được lợi ích thì bỏ.
- **Phần nằm trong nhân thì dùng của Linux**: mạng, ổ đĩa, USB, quạt, cảm biến, bộ giải mã video và chip AI. Chỉ tự viết driver trong nhân khi Linux chưa có. Từ đó trở lên là phần Rust của mình, nói thẳng với cửa mà nhân mở ra, xem *Cầu nối phần cứng*.

Chỉ giữ một thành phần trung gian có sẵn khi tự viết sẽ kém an toàn hoặc mất tính năng, ví dụ mã hoá, PostgreSQL và ffmpeg. Khi đó ghi lý do một câu cạnh chỗ dùng.

## Buddy OS: nền Linux, phần riêng tự viết

Người dùng chọn ngày 30/12/2026: Buddy OS chạy trên nhân Linux 7.3 rút gọn, là bản hỗ trợ dài hạn tới tháng 10/2028, phần riêng viết bằng Rust. Nhân tự viết trước đó đã xoá khỏi repo (bản cuối ở commit `2749643`), không viết lại nếu người dùng không yêu cầu.

- **App không cần thì bỏ**: đây là nguyên tắc đứng đầu, để gọn nhất, nhanh nhất và ít tốn nhất. Bắt đầu từ số không rồi thêm từng thứ, không lấy bản đầy đủ rồi cắt bớt. Mỗi tuỳ chọn nhân, chương trình và file trong ảnh phải chỉ ra được phần nào của app cần nó, không chỉ ra được thì bỏ. Không bỏ thứ giữ an toàn, giữ dữ liệu hoặc giúp máy tự phục hồi. Mỗi lần dựng ghi lại cỡ ảnh, bộ nhớ và thời gian khởi động, tăng thì phải có lý do.
- **Linux lo**: nhân, driver, mạng, hệ thống file, bản vá bảo mật. Dùng một phiên bản cố định, bỏ phần app không dùng, không vá nhân nếu còn cách khác. Lấy các bản vá 7.3.x, không đổi dòng nhân nếu người dùng không yêu cầu.
- **Tự viết bằng Rust, đi từ nhu cầu của app**: khởi động, giữ các chương trình chạy, cập nhật và quay về bản cũ, theo dõi sức khoẻ máy. Không mang theo Docker, systemd, SSH hay trình quản lý gói.
- **Mượn có kiểm soát**: đồ có sẵn được dựng từ mã nguồn ở phiên bản cố định, chỉnh cho đúng chip, bộ nhớ và ổ đĩa của máy đích, đo trước và sau. Chỉnh nào không cho lợi ích đo được thì bỏ. Mỗi thay đổi là một bản vá nhỏ áp lại tự động, để lấy được bản vá bảo mật ngay khi có. Không đổi định dạng dữ liệu, giao thức sao chép hay thuật toán mã hoá.
- **Tự viết phải chứng minh được**: qua cùng bộ thử với thứ nó thay, gồm cả lúc hỏng, bị tấn công và mất điện, và số đo không kém hơn. Chưa đạt thì chưa thay. Mã nguồn của người khác chỉ đọc để lấy sự kiện, không chép, giữ đúng giấy phép.
- **Nhiều nền phần cứng**: không gắn với riêng Raspberry Pi. Cùng một mã nguồn nhân, một ảnh cho chip ARM và một ảnh cho chip Intel, AMD. Ảnh tự nhận ra máy lúc khởi động và chỉ bật driver máy đó cần. Thứ tự làm: Pi 5 với Hailo-8, máy tính mini có chip AI của Intel hoặc AMD, rồi Rockchip RK3588.
- **Người dùng đánh giá bằng kết quả trên máy thật**, không cần đọc code: app chạy liên tục 30 ngày, rút điện 20 lần không mất dữ liệu đã báo là lưu xong, bản cập nhật lỗi thì tự quay về bản cũ. Chưa đạt cả ba thì chưa thay Docker, và phải nói rõ điều nào mới thử trên máy ảo.
- **Không viết lại thứ của app đang chạy tốt** chỉ vì nó không phải của mình.

### Định hướng: Smart IoT

Người dùng chọn ngày 31/12/2026: phát triển Buddy OS thành hệ điều hành hỗ trợ tốt nhất và tối ưu nhất cho Smart IoT. Camera là một loại thiết bị trong số đó, cùng với cảm biến, đèn, ổ cắm, rèm, khoá, công tơ và thiết bị của các nhà khác.

Buddy OS vẫn chỉ chạy Buddy Vision, không phải hệ điều hành chung để cài chương trình khác. "App không cần thì bỏ" vẫn đứng đầu: thêm một chuẩn kết nối khi app có tính năng dùng tới nó, trong cùng lần làm.

- **Nói thẳng với thiết bị**: phần của mình nói trực tiếp với cổng USB, cổng nối tiếp, Bluetooth và mạng. Không thêm dịch vụ, Node.js, Python hay container đứng giữa. Thay một cầu nối có sẵn như Zigbee2MQTT chỉ khi bản của mình qua được cùng bộ thử và nhận được các thiết bị người dùng đang có.
- **Một mô hình thiết bị**: mọi chuẩn đều cho ra cùng một kiểu thiết bị, số đo và lệnh, theo cách `server/spoke/gateway.go` đang làm. *Tự động hoá*, *Thông báo* và trang *Thiết bị* không cần biết thiết bị nói chuẩn nào.
- **Thứ tự**: các chuẩn app đã có, gồm MQTT, Matter qua mạng nhà và Modbus TCP, rồi Zigbee qua USB, Bluetooth năng lượng thấp để thêm thiết bị Matter, Thread, sau cùng là Z-Wave và chuẩn khác khi có nhu cầu thật.
- **Chạy tại nhà, không cần Internet**: nhận tin, tự động hoá và ra lệnh vẫn chạy khi mất mạng ngoài. Mất Hub thì Spoke tự lo phần của nhà đó.
- **Phản ứng nhanh và đều**: đo từ lúc cảm biến báo tới lúc lệnh rời máy, trung vị và p99, cả khi máy đang xử lý video. Phần xử lý của mình dưới 1 ms. Thời gian của sóng vô tuyến và thiết bị ghi riêng. Việc của thiết bị được ưu tiên hơn việc nhận diện và nén video.
- **Không mất và không làm hai lần**: lệnh và sự kiện quan trọng được lưu trước khi báo xong. Khởi động lại thì đọc trạng thái thật của thiết bị, không phát lại lệnh cũ. Danh sách thiết bị và khoá ghép nối nằm trong bản sao lưu và đi theo sang Hub phụ.
- **An toàn**: thiết bị IoT được coi là không đáng tin. Mỗi thiết bị một khoá khi chuẩn cho phép, chỉ được nói phần của nó, và không tới được cơ sở dữ liệu hay Internet qua Buddy OS. Khoá cửa không tự mở bằng tự động hoá. IPv6 nếu cần cho Matter hoặc Thread thì chỉ mở trong nhà, không nghe từ Internet.
- **Cắm vào là nhận**: cắm USB thu phát hoặc thiết bị mới thì app tự nhận ra và hỏi một câu để thêm. Rút ra thì phần còn lại vẫn chạy và app báo rõ.
- **Chứng minh bằng thiết bị**: mỗi chuẩn có bộ thiết bị giả lập chạy trong phép thử tự động, gồm mất sóng, gói hỏng và mất điện. Chưa thử với thiết bị thật thì ghi rõ trong app và trong ghi chú phát hành.

### Cầu nối phần cứng

Người dùng yêu cầu ngày 30/12/2026: phần Rust tương tác sâu và trực tiếp với phần cứng, là cầu nối trong suốt, bỏ các bước trung gian và chuyển đổi.

- **Một đường thẳng**: camera, bộ giải mã của máy, chip AI, kết quả cho app. Khung hình nằm yên một chỗ, các phần cứng chuyền tay nhau cùng vùng nhớ đó (DMA-BUF). Không chép, không nén lại, không đổi qua ảnh JPEG ở giữa.
- **Bỏ thư viện của hãng lúc chạy**: Rust nói thẳng với driver trong nhân (`/dev/accel`, V4L2, DRM), không qua OpenVINO, HailoRT hay RKNN. Công cụ của hãng chỉ dùng lúc dựng, để đổi mô hình AI sang dạng của chip. Chip nào chưa làm được vậy thì ghi rõ, và dùng thư viện của hãng sau cùng một giao diện hẹp.
- **Một giao diện, mỗi chip một driver**: phần gọi chỉ biết "tìm người" hay "đọc khuôn mặt". Thêm chip mới là thêm một driver.
- **Luôn có đường dự phòng**: chip hỏng, treo hoặc không có thì CPU làm thay, app báo rõ.
- **Đo số lần chép và độ trễ từng chặng** trên mỗi nền. Chặng nào không bỏ được thì ghi lý do.

Những thứ còn mượn và vì sao:

| Thứ còn mượn | Vì sao | Làm lại cho Buddy OS | Khi nào thay |
|---|---|---|---|
| Nhân Linux | Driver, mạng, ổ đĩa và bản vá đã được rất nhiều người dùng thử, có sẵn driver cho chip AI của Intel, AMD, Rockchip | Chỉ dựng phần máy đích và app cần | Không thay |
| Driver Hailo của hãng, chỉ phần trong nhân | Khe PCIe của Pi 5 không có lớp chắn bộ nhớ (IOMMU), nên không giao chip cho một chương trình thường một cách an toàn | Phần trên nhân là Rust của mình, không dùng HailoRT | Máy có IOMMU thì dùng thẳng driver Rust trong `server/face/hailo` |
| PostgreSQL | Toàn vẹn dữ liệu, sao chép giữa hai máy | Bỏ phần không dùng, chỉnh bộ nhớ, tiến trình, cách ghi và cách nối cho máy đích; giữ nguyên định dạng và giao thức sao chép | Không thay |
| Mã hoá, TLS | Tự viết dễ có lỗ hổng không ai thấy | Chỉ chọn phần cần và bật lệnh mã hoá của chip, không sửa thuật toán | Không thay |
| ffmpeg | Quá nhiều định dạng video của các hãng | Chỉ dựng các định dạng camera thật sự dùng, ảnh đi thẳng vào vùng nhớ mà phần nhận diện đọc | Thay từng phần khi có bộ giải mã riêng cho phần cứng |

### Prompt dựng nhân Linux 7.3 cho Buddy OS

Người dùng yêu cầu ngày 31/12/2026. Mỗi lần dựng, chỉnh hoặc nâng nhân thì giao nguyên phần này cho agent viết và agent phản biện, kèm máy đích và việc cụ thể của lần đó.

> **Mục tiêu.** Dựng nhân Linux 7.3 nhỏ nhất, khởi động nhanh nhất và phục vụ Buddy Vision hiệu quả nhất, để các chương trình Rust phía trên nói thẳng với phần cứng. Không viết lại nhân bằng Rust.
>
> **Đọc trước.** `os/README.md`, `os/kernel/build.sh`, `common.config`, `arm64.config`, `x86_64.config`, `os/kernel/patches/`, và phần *Buddy OS* cùng *Cầu nối phần cứng* của file này.
>
> **Ranh giới giữa nhân và Rust**
>
> 1. Nhân giữ: khởi động chip, bộ nhớ, lịch chạy, ngắt, mạng, ổ đĩa, USB, lớp chắn bộ nhớ, driver camera, giải mã và chip AI.
> 2. Rust giữ: `loader`, `init`, cập nhật, sức khoẻ máy, và phần trên của driver, mở thẳng `/dev/accel`, `/dev/video*`, `/dev/dri`, `/dev/dma_heap`. Việc nào làm được ở phía Rust với cửa sẵn có của nhân thì không thêm vào nhân.
> 3. Linux chưa có driver thì viết module bằng Rust ngay trong cây nhân, và chỉ khi đó mới bật `CONFIG_RUST`. Không viết driver mới bằng C. Bản vá C chỉ để sửa lỗi nhỏ của mã có sẵn.
> 4. Không có module nạp lúc chạy. Mọi thứ nằm sẵn trong nhân.
>
> **Cách làm**
>
> 1. **Nguồn**: cây `rpi-7.3.y` ở đúng commit và tổng kiểm tra trong `os/kernel/source`, một mã nguồn cho mọi máy. Có bản 7.3.x mới thì lên bản đó trước, chạy lại phép thử, rồi mới chỉnh.
> 2. **Cấu hình**: bắt đầu từ `allnoconfig`. Mỗi nhóm tuỳ chọn có một dòng nói phần nào của app cần nó. Thứ chung nằm ở `common.config`, thứ của chip nằm ở file của chip. Tuỳ chọn xin mà nhân bỏ đi thì bản dựng phải dừng lại.
> 3. **Đo mốc trước**: cỡ nhân, bộ nhớ nhân dùng, thời gian từ lúc có điện tới câu trả lời đầu tiên, rồi các việc thật của app: API p50 và p99, ghi PostgreSQL, chuyển video 8 camera, nhận diện, và phần trăm CPU khi rảnh.
> 4. **Thử từng tuỳ chọn một**, theo bảng dưới. Mỗi lần ít nhất 5 lượt, xen kẽ bản cũ và bản mới, ghi trung vị và độ dao động. Chỉ giữ khi lợi ích lớn hơn dao động và không số nào khác xấu đi đáng kể.
> 5. **Thử lại đủ bộ** `os/try/try.py` và `os/try/hub.py` trên cả hai loại chip với bản cuối, gồm mất điện, nhân hỏng, treo máy và bản cập nhật lỗi.
> 6. **Ghi lại** ở `os/kernel/TUNING.md`: tuỳ chọn, số trước, số sau, giữ hay bỏ, lý do, đo trên máy nào.
>
> **Các tuỳ chọn cần thử**
>
> | Việc của app | Thử |
> |---|---|
> | Mọi việc | Tối ưu cả khối khi nối (`LTO_CLANG_THIN`), tối ưu theo cỡ hay theo tốc độ. Bỏ mã không ai gọi (`LD_DEAD_CODE_DATA_ELIMINATION`) chưa có cho hai loại chip này ở 7.3 |
> | API trả lời nhanh khi đang xử lý video | `PREEMPT_LAZY` so với `PREEMPT`, `HZ` 250 so với 1000, `SCHED_CLUSTER` |
> | PostgreSQL và mô hình AI đọc nhiều bộ nhớ | Trang nhớ lớn chỉ cho chương trình xin (`TRANSPARENT_HUGEPAGE_MADVISE`), trang 64 KB gộp trên ARM (`ARM64_CONTPTE`), chọn trang bỏ đi khi đầy (`LRU_GEN`) |
> | Đọc hệ thống nén lúc khởi động | Kiểu nén nhân, cỡ khối erofs, giải nén theo từng nhân chip (`EROFS_FS_PCPU_KTHREAD`) |
> | Video tới điện thoại qua mạng yếu | `TCP_CONG_BBR` so với cubic, đo trên đường truyền có mất gói |
> | Video và chip AI không chép dữ liệu | `DMABUF_HEAPS`, bộ giải mã của Pi 5, `DRM_ACCEL` cùng driver của Intel, AMD, RK3588. Chỉ bật khi phần Rust dùng tới đã có trong cùng lần làm |
> | Máy đích cụ thể | Lệnh riêng của chip, và tối ưu theo số đo chạy thật (`AUTOFDO_CLANG`), sau khi có máy thật |
>
> **Không đánh đổi.** Không tắt bản vá lỗi chip, `KASLR`, chống ghi đè bộ nhớ, `seccomp`, `landlock`, watchdog hay ghi chắc xuống đĩa để lấy tốc độ. Không vá thứ Linux sẽ tự sửa. Bản vá riêng giữ ít nhất, mỗi bản nói rõ vì sao và khi nào bỏ được.
>
> **Số đo nào tin được.** Máy ảo chạy từng lệnh chỉ dùng để so cỡ, bộ nhớ và đúng sai. Tốc độ đo trên máy ảo có tăng tốc phần cứng, cùng loại chip. Con số cho Pi 5 và chip AI chỉ được chốt trên máy thật. Trước đó ghi "chưa đo trên máy thật" và để giá trị mặc định của Linux.
>
> **Coi là xong khi** nhân dựng lại hai lần ra cùng một file, mọi phép thử đạt trên hai loại chip, không số nào kém mốc mà không có lý do, `TUNING.md` đầy đủ, và Fable đã phản biện theo quy trình bên dưới.

## Opus điều phối, Sonnet viết code, Fable phản biện

Người dùng yêu cầu ngày 31/12/2026, áp dụng cho mọi việc viết code trong dự án: `server/`, `server/web/`, `ios/`, `os/`, `deploy/`. Dùng bản mới nhất có sẵn của mỗi model.

1. **Opus điều phối**: hiểu yêu cầu, chọn cách làm, chia việc và giao cho agent, mỗi việc kèm mục tiêu, file liên quan, quy tắc phải theo và cách kiểm tra. Opus không tự viết code.
2. **Sonnet viết code**: agent `model: "sonnet"`, viết cả phép thử, chạy thử, và đo khi việc cần số đo.
3. **Fable phản biện và tối ưu**: agent riêng `model: "fable"`, chỉ nhận mã nguồn và yêu cầu, không nhận kết luận của bên viết. Fable tìm lỗi thật kèm cách tái hiện, rồi đề xuất tối ưu sát với việc app làm.
4. **Opus kiểm lại từng ý**: ý đúng thì giao Sonnet sửa và thêm phép thử để lỗi không quay lại, ý không nhận thì ghi lý do. Sau đó Opus tự kiểm tra kết quả rồi mới đưa vào `main`.

Mọi thay đổi code phải qua bước 3 và 4 trước khi vào `main`. Chỉ sửa lời, tài liệu hoặc phép thử thì Opus tự làm được và không cần phản biện.

Thiếu một trong ba model thì báo cho người dùng, không lặng lẽ thay bằng model khác.

**Riêng `os/`** (cấu hình nhân, khởi động, cập nhật, ổ đĩa, driver và phần xử lý chuyên biệt cho app): Sonnet viết bằng Rust. Fable tìm thêm các lỗi mất dữ liệu, máy không khởi động lại được, an toàn bộ nhớ, khác biệt giữa máy ảo và máy thật, bị tấn công, và đề xuất tối ưu kèm số đo trước và sau. Mỗi cột mốc cũng phải qua bước 3 và 4.

## Thiết kế theo Apple Human Interface Guidelines

Nền chung cho web và iPhone là [Apple Human Interface Guidelines](https://developer.apple.com/design/human-interface-guidelines) (HIG). Trên web, lấy nguyên tắc và số đo của HIG rồi làm theo cách quen thuộc của trình duyệt. Chỗ HIG không nói thì theo [WCAG 2.2](https://www.w3.org/TR/WCAG22/) mức AA, [ISO 9241-110](https://www.iso.org/standard/75258.html) và [hướng dẫn trang cài đặt của Android](https://source.android.com/docs/core/settings/settings-guidelines). Lời người dùng nói trong dự án thắng mọi tài liệu này. Khi cần số hoặc quy tắc chưa có ở đây, mở trang HIG hiện hành, không viết theo trí nhớ.

**Gom theo chức năng**

- Tính năng gần giống nhau nằm chung một mục. Trước khi thêm mục mới, tìm mục đã có câu trả lời cho cùng một câu hỏi của người dùng: ai được vào (*Tài khoản*), báo tới đâu (*Thông báo*), khi nào app tự làm (*Tự động hoá*), ở nhà nào (*Địa điểm*), máy nào (*Thiết bị*), máy chủ chạy ra sao (*Máy chủ*). Ví dụ *Lời nhắc* nằm trong *Thông báo*, *Hoạt động thường nhật* trong *Địa điểm*, *Chẩn đoán* trong *Máy chủ*.
- Nhiều nhất hai cấp: mục, rồi các phần trong mục. *Cài đặt* giữ không quá 8 mục, mỗi mục không quá 5 phần. Nhiều hơn thì gom lại, không thêm cấp.
- *Cài đặt* chỉ chứa thứ ít khi đổi. Tuỳ chọn của một việc nằm ngay ở màn hình làm việc đó.
- Gom hoặc dời một phần thì giữ nguyên địa chỉ của nó (`#/settings/<id>`) và quyền xem. *Trợ giúp* dùng cùng cách chia nhóm.

**Đặt tên**

- Một khái niệm, một hoặc hai từ phổ thông, dịch thẳng được sang tiếng Anh: *Thông báo* là Notifications, *Sao lưu* là Backup. Tên mục, trang và phần không có "và", "and", "&" hay dấu phẩy. Cần tới chúng nghĩa là đang gom sai hoặc tên còn dài.
- Một thứ chỉ có một tên ở mọi nơi: menu, đầu trang, *Trợ giúp*, thông báo, web và iPhone.
- Tránh tên chung chung như "Khác", "Chung", "Quản lý", và thuật ngữ khi có từ thường. Tên riêng như Router, Firmware, Passkey giữ nguyên.
- Nút bắt đầu bằng động từ và nói đúng việc sẽ xảy ra. Nút làm hai việc thì được nói cả hai, như "Lưu và bật".
- Chỉ viết hoa chữ đầu.

**Cỡ chữ**

Toàn app chỉ có sáu cỡ. Web dùng biến trong `server/web/app.css`, không viết số riêng. iPhone dùng kiểu chữ hệ thống, không đặt số cố định, để chữ lớn theo cài đặt của máy.

| Dùng cho | Web | iPhone |
|---|---|---|
| Mã cần chép | `--big` 34px | `.largeTitle` |
| Tên trang | `--title` 24px | tiêu đề của thanh điều hướng, `.title2` trong trang |
| Tên app, tên thẻ, tên hộp thoại | `--head` 18px | `.headline` |
| Nội dung, menu, nút | `--body` 16px | `.body` |
| Lời giải thích | `--small` 14px | `.subheadline` |
| Chữ trên hình, dưới biểu tượng menu | `--mini` 12px | `.caption` |

- Muốn nổi bật thì đổi độ đậm hoặc màu trước, đổi cỡ sau. Chỉ có các độ đậm 400, 500, 600 và 700. Không dùng nét mảnh. Không có chữ nào dưới 12px.
- Mỗi trang có một tên trang. Tên thẻ luôn nhỏ hơn tên trang và lớn hơn nội dung.

**Bố cục và thao tác**

- Việc quan trọng nhất ở trên và bên trái. Mỗi màn hình có một nút chính, nhiều nhất hai. Nút xoá không bao giờ là nút chính.
- Vùng bấm 44 x 44, cách nhau ít nhất 12. Khoảng cách theo quy tắc ở đầu `app.css`.
- Hiện phần cơ bản trước, phần ít dùng mở ra khi cần. Việc hằng ngày làm được trong hai lần bấm từ trang đầu.
- Dùng nút, công tắc, hộp thoại quen thuộc của nền tảng. Cùng một việc thì cùng một kiểu nút ở mọi trang.
- Mỗi thao tác có phản hồi ngay tại chỗ. Hoàn tác được thì cho hoàn tác, không hoàn tác được thì hỏi trước. Lỗi nói rõ chuyện gì và làm gì tiếp.
- Độ tương phản ít nhất 4,5:1, chữ từ 24px hoặc chữ đậm từ 19px ít nhất 3:1, ở cả nền sáng và nền tối. Không báo trạng thái chỉ bằng màu. Mọi nút có tên cho trình đọc màn hình và dùng được bằng bàn phím.

**Trước khi coi là xong**, mở màn hình đã sửa ở cỡ máy tính và điện thoại, nền sáng và nền tối, tiếng Việt và tiếng Anh. Thêm hoặc đổi nhiều màn hình thì chấm lại bằng [`/impeccable critique`](https://github.com/pbakaus/impeccable), mốc là 32/40.

## Mỗi tính năng mới phải có trợ giúp bằng hình

Người dùng ít đọc chữ. Thêm một tính năng, hoặc đổi cách dùng một tính năng, thì viết luôn trợ giúp trong cùng lần đưa vào `main`, không để lại làm sau:

1. **Mẹo nhanh**: một hoặc hai câu ngắn ở nút "?" ngay cạnh tính năng, qua `helpLink('<id>')`.
2. **Chủ đề trong Trợ giúp**: thêm vào `HELP` trong `server/web/guide.js`, đúng nhóm, 2 đến 6 hình, mỗi hình một câu. Hình vẽ bằng các mảnh có sẵn trong file đó (`page`, `row`, `press`, `seen`, `phone`...), cùng phong cách với các chủ đề cũ.
3. **Nói cả giới hạn**: điều tính năng không làm được, hoặc có thể nhầm, nằm ở `note`.
4. **Hai ngôn ngữ**: tiếng Việt trong code, tiếng Anh trong `server/web/en.json`.
5. **iPhone**: cùng chủ đề, cùng lời trong `ios/BuddyVision/Guide.swift`, hình vẽ lại bằng `node ios/pictures.mjs`. Nếu phần iPhone do luồng khác làm thì bàn giao rõ chủ đề nào mới.

Hình luôn dùng dữ liệu mẫu, không bao giờ dùng ảnh thật trong nhà, vì repo công khai. Trước khi coi là xong, mở trang Trợ giúp ở cỡ máy tính và điện thoại, nền sáng và nền tối, xem chữ trong hình có bị tràn không.

## Mỗi lần đưa vào `main` là một phiên bản có ghi chú

Người dùng thấy số phiên bản và ghi chú phát hành trong *Cài đặt*, *Cập nhật*. Khi thay đổi `server/` hoặc `deploy/docker/` theo cách người dùng nhận ra được, thêm một file trong cùng lần đưa vào `main`:

1. Lấy `main` mới nhất, xem số lớn nhất bằng `ls server/releases | sort -V | tail -1`, rồi tạo `server/releases/<số kế tiếp>.json` theo mẫu của file đó. `date` là giờ hiện tại, múi giờ `+07:00`.
2. **Số**: có tính năng mới thì tăng số giữa (`1.16.2` lên `1.17.0`). Chỉ sửa lỗi hoặc cải thiện thì tăng số cuối (`1.16.2` lên `1.16.3`). Số đầu chỉ tăng khi người dùng yêu cầu.
3. **Ghi chú**: `title` ngắn, rồi `new`, `better`, `fixed`, bỏ nhóm trống. Mỗi dòng một câu, viết cho người dùng app: họ làm được gì, hết lỗi gì. Không nhắc tên file, hàm hay commit. Có cả tiếng Việt và tiếng Anh.
4. Luồng khác đã lấy mất số đó thì đổi sang số kế tiếp và sửa `date`. Không sửa số hay ghi chú của phiên bản đã vào `main`.

Thay đổi chỉ có bên trong (kiểm thử, dọn code, tài liệu) thì không cần file. App tự ghi đó là bản dựng lại của số hiện tại. Không có danh sách nào khác phải sửa: file có số lớn nhất là phiên bản của máy chủ, và `TestReleases` kiểm tra số, ngày và hai ngôn ngữ. App chỉ hiện 18 phiên bản gần nhất và tự bỏ bản cũ hơn, nên không cần xoá file.
