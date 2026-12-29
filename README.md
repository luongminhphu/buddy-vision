# Buddy Vision

Giao diện web cho máy tính và điện thoại, cùng ứng dụng iPhone, để quản lý camera của mọi hãng hỗ trợ ONVIF trên một giao diện. Máy chủ tự cài đặt bằng Docker hoặc Kubernetes.

- **Bản đồ nhà 3D sống**: quét nhà bằng điện thoại hoặc nhập kích thước phòng, đặt camera vào mô hình, khu vực có chuyển động sẽ sáng lên. Trên web có hai cách quét: nhập tệp GLB từ ứng dụng quét 3D, hoặc quét phòng ngay trong trình duyệt điện thoại (tường và sàn phủ ảnh thật, kích thước gần đúng). Người bị giới hạn khu vực không xem được mô hình quét, vì trong đó có hình mọi phòng.
- **Trợ lý nhà**: hỏi "Cổng đã đóng chưa?" và nhận câu trả lời từ ảnh camera. Tính năng này tắt cho tới khi bạn cấu hình dịch vụ AI.
- **Giữ nhà**: nhắc cả nhà khi cửa, cửa cuốn mở quá lâu, đèn còn sáng, có người hoặc có thể có người giao hàng. Ai bấm "Để tôi lo" thì người khác biết để khỏi lo nữa.
- **Thời tiết hôm nay**: ở trang từng camera, gồm Nắng và Mưa. Phần Mưa nhắc cả nhà khi có vẻ đang mưa mà đồ còn phơi, và cần AI. Ở phần Nắng, quản trị viên vẽ tối đa 3 vùng, như dây phơi hay chỗ để xe, trên camera đứng yên. Sau ít nhất 3 ngày nắng, ứng dụng cho biết vùng đó thường có nắng lúc nào, không cần AI. Khi nhiều mây, ứng dụng nói chưa chắc. Giờ theo `TZ` của máy chủ.
- **Cá nhân hoá**: mỗi người tự sắp xếp, ẩn hiện từng mục, chọn màu và kiểu sáng tối. Cách sắp xếp theo tài khoản, giống nhau trên iPhone và web.
- **Tiếng Việt và tiếng Anh**: chọn ở màn hình đăng nhập hoặc trong *Cài đặt*, *Cá nhân hoá*, *Giao diện*. Trang web, trang đăng nhập, email chứa mã, lỗi và thông báo đều theo ngôn ngữ mỗi người chọn. Ứng dụng iPhone theo ngôn ngữ chọn cho ứng dụng trong phần Cài đặt của iPhone. Khi sửa câu chữ, sửa cả bản tiếng Anh trong `server/web/en.json` (trang web), `server/en.json` (máy chủ) hoặc `ios/BuddyVision/Localizable.xcstrings` (iPhone), nếu thiếu thì bài kiểm tra sẽ báo.
- **Cơ bản**: xem trực tiếp, chụp ảnh, xoay, phóng to, vị trí lưu sẵn. Màn hình này giống nhau cho mọi camera. Trên web, đặt được tới 3 khung nhỏ lên hình lớn, và cửa sổ nổi ghép 4 camera trên Chrome, Edge.
- **Riêng tư**: bấm con mắt trên một camera để che camera đó với cả nhà, bấm lần nữa để mở lại, hoặc hẹn giờ tự mở. Trong lúc che, máy chủ không đưa ra hình trực tiếp, ảnh chụp, sự kiện hay đoạn xem lại của lúc đó, và không gửi hình cho AI. Camera hoặc đầu ghi có thể vẫn ghi hình; camera Dahua, Imou có tính năng tự che ống kính thì được bảo che luôn. Chưa thử trên camera thật.
- **Rewind (Tìm checkpoint)**: khoanh một chỗ trên hình, app tìm ngược trong 24 giờ xem chỗ đó đổi từ lúc nào và mở đúng đoạn video. Cần bản ghi trên camera hoặc đầu ghi, và cần AI.
- **Nâng cao**: tuỳ chọn riêng mà từng camera báo là có. Hikvision, Annke, Dahua và TP-Link VIGI có thêm công tắc cho tính năng AI, đèn, âm thanh, chữ trên hình và ghi hình.
- **Firmware**: phiên bản từng camera đang chạy, bản mới do chính camera Hikvision, Annke, Dahua hỏi hãng mỗi ngày, hoặc trang của hãng để lấy file rồi tải lên. Quản trị viên xác nhận từng camera, mỗi lần một camera. Chưa thử trên camera thật.
- **Sức khoẻ camera** (trang *Quản trị*): chỉ quản trị viên mở được. Khoảng 30 giây một lần, máy chủ đo mỗi camera có trả lời không, nhanh hay chậm, và đang gửi bao nhiêu hình tới máy chủ. Số liệu giữ 7 ngày. Camera có SNMP (nên dùng SNMP 3) còn cho biết tổng lưu lượng gửi và nhận. Máy chủ chỉ đọc qua SNMP, và mật khẩu SNMP được mã hoá như mật khẩu camera.
- **Router** (Cài đặt, mục Router): nối UniFi bằng tài khoản chỉ xem để biết lưu lượng của mọi camera. Bật nhận NetFlow 9, IPFIX hoặc sFlow từ router để biết camera kết nối tới IP và nước nào. Khi bật, máy chủ mở cổng UDP 2055 trong mạng nhà và chỉ nhận từ địa chỉ router đã nhập. Bản Docker dùng mạng của máy chủ nên không cần khai báo thêm cổng, nhưng tường lửa của máy (như `ufw`) phải cho cổng này đi qua từ router. Đừng mở cổng này ra Internet. Nước được tra ngay trong máy chủ: This site or product includes IP2Location LITE data available from https://lite.ip2location.com.

| Quyền | Người xem | Người vận hành | Quản trị viên |
| --- | --- | --- | --- |
| Xem trực tiếp, sự kiện, bản đồ | Có | Có | Có |
| Nhận cảnh báo, bấm "Để tôi lo", tự sắp xếp giao diện | Có | Có | Có |
| Xoay camera, che riêng tư, chỉnh hình ảnh, hỏi Trợ lý nhà, gán tên | | Có | Có |
| Luồng video, tính năng AI của camera, rơ-le, khởi động lại | | | Có |
| Thêm camera, sửa bản đồ, khu vực, lời nhắc, người dùng | | | Có |
| Quản trị: sức khoẻ và băng thông camera | | | Có |

**Khu vực**: chia camera theo địa điểm, toà nhà, tầng, phòng hoặc khoảng sân. Có thể bỏ qua cấp không dùng. Quản trị viên cho mỗi người xem tất cả, vài khu vực, vài camera, hoặc kết hợp cả hai. Máy chủ chặn camera ngoài quyền ở mọi nơi, gồm hình, sự kiện, bản đồ, cảnh báo và thông báo đẩy.

## 1. Chuẩn bị đăng nhập

Bạn cần một tên miền thật có HTTPS, ví dụ `camera.example.com`. Google không nhận địa chỉ IP hay đuôi `.local`. Tên miền có thể trỏ tới địa chỉ nội bộ như `192.168.1.10`.

**Google**: tạo OAuth client loại *Web application* trong Google Cloud Console, với redirect URI `https://<tên miền>/auth/google/callback`.

**Entra ID**: tạo App registration loại Web, với redirect URI `https://<tên miền>/auth/entra/callback`, rồi tạo client secret. Trong *Token configuration*, thêm optional claim `amr` cho ID token để máy chủ biết người dùng đã qua MFA của Microsoft.

**Mã qua email**: đặt `BV_SMTP_HOST`, `BV_SMTP_USER` và `BV_SMTP_PASSWORD` để máy chủ gửi được thư. Với Gmail, dùng `smtp.gmail.com:587` và một mật khẩu ứng dụng. Người dùng nhập email, nhận mã 8 số dùng được trong 10 phút, rồi nhập thêm mã từ ứng dụng xác thực. Chỉ email đã được quản trị viên thêm mới nhận được mã.

Bạn chỉ cần cài một trong ba cách trên để đăng nhập lần đầu. Sau đó, quản trị viên thêm hoặc đổi hai cách kia trong *Cài đặt*, giá trị đặt trong app được ưu tiên hơn `.env`.

**MFA**: Google không cho ứng dụng biết người dùng đã qua MFA hay chưa. Vì vậy máy chủ luôn hỏi thêm mã 6 số từ ứng dụng xác thực. Tài khoản Entra chỉ được bỏ qua bước này khi token xác nhận đã qua MFA.

## 2. Cài máy chủ

Máy chủ phải vào được mạng của camera.

### Docker (Linux)

```sh
cd deploy/docker
cp .env.example .env     # điền tên miền, khoá và thông tin đăng nhập
docker compose up -d --build
```

Caddy tự xin chứng chỉ HTTPS. Cách mặc định cần cổng 80 hoặc 443 vào được từ Internet. Nếu không muốn mở máy chủ ra Internet, có hai cách:

- Tên miền nằm trên Cloudflare: bỏ dấu `#` trước ba dòng `COMPOSE_FILE`, `BV_BIND` và `CLOUDFLARE_API_TOKEN` trong `.env`. Cách này chỉ dùng cổng 443, nên khi mở trang phải gõ đủ `https://`.
- Có chứng chỉ riêng: đặt vào `deploy/docker/certs/cert.pem` và `key.pem`, rồi bỏ dấu `#` trước dòng `tls` trong `Caddyfile`.

Nếu trang chưa mở được, chạy `docker compose ps` và `docker compose logs server` để xem lý do.

Mở `https://<tên miền>` trên máy tính hoặc điện thoại để dùng giao diện web, hoặc nhập địa chỉ đó vào ứng dụng iPhone.

### Cập nhật

Chạy một lần trên máy chủ, trong `deploy/docker`:

```sh
sh updater.sh install
```

Từ đó, quản trị viên bấm *Cập nhật* trong *Cài đặt*. Lệnh trên cài một chương trình nhỏ của systemd (`updater.sh`) chạy ngoài container. App chỉ gửi được hai yêu cầu, kiểm tra và cập nhật, không gửi được lệnh. GitHub dựng và kiểm thử sẵn từng phiên bản cho cả máy PC và Raspberry Pi (bản 64 bit), nên máy chủ chỉ tải về. Máy chỉ tự dựng khi chưa có bản dựng sẵn cho nó, và trên Raspberry Pi việc đó có thể mất hơn một giờ. Trước khi cập nhật, máy chủ tự sao lưu. Bản mới không chạy được thì máy quay lại bản cũ. `.env` được giữ nguyên.

Mỗi phiên bản có số và ghi chú phát hành, đọc được trong app trước khi cập nhật. Ghi chú nằm ở `server/releases`, mỗi phiên bản một file.

Trên Kubernetes, đổi tag ảnh trong `kustomization.yaml` như thường lệ.

### Camera Xiaomi

Camera Xiaomi không có ONVIF và RTSP. Bấm *Thêm camera*, *Thêm camera Xiaomi, IMILAB*, đăng nhập tài khoản Xiaomi Home rồi chọn camera. Máy chủ đọc hình bằng [go2rtc](https://github.com/AlexxIT/go2rtc), có sẵn trong ảnh Docker, với [các mẫu này](https://github.com/AlexxIT/go2rtc/blob/master/internal/xiaomi/DEVICES.md). Mỗi lần kết nối cần Internet để lấy khoá từ Xiaomi, còn hình vẫn chạy trong mạng nhà. Camera đã thêm theo cách cũ, qua `--profile xiaomi`, vẫn chạy.

### Camera ở nhà khác (Hub và Spoke)

Máy chủ là Hub. Mỗi nhà khác cần một Spoke: thiết bị nhỏ luôn cắm điện, tự tìm camera ở đó và tự nối về máy chủ. Router ở nhà đó không phải chỉnh gì.

1. Vào *Quản trị*, bấm *Thêm nhà*, rồi tải ảnh thẻ nhớ.
2. Ghi file đó vào thẻ nhớ từ 8 GB bằng Raspberry Pi Imager, mục *Use custom*.
3. Ở nhà kia, lắp thẻ vào Raspberry Pi 4, cắm dây mạng và nguồn. Sau khoảng 2 phút, bấm *Thêm camera ở đây*.

Không có Raspberry Pi thì mở liên kết của nhà đó trên một máy Windows hoặc Linux luôn bật. Kết nối dùng TLS 1.3 và luôn kiểm tra chứng chỉ, nên máy chủ cần tên miền có HTTPS. Mỗi nhà có khoá riêng, gỡ nhà là khoá hết hiệu lực. Chương trình và hệ điều hành trên Spoke tự cập nhật theo máy chủ. Bật *Spoke tự làm việc* trong *Quy tắc* thì khi mất mạng nó vẫn nghe camera, giữ sự kiện và bật đèn, còi ở đó.

### Nhiều người xem cùng lúc

Máy chủ chỉ đọc mỗi camera một lần rồi chia cho mọi người xem. Bản web nhận từng khung hình ngay khi có, trên cùng địa chỉ và cổng với phần còn lại, nên hình chỉ trễ vài phần mười giây (`server/now.go`). Trình duyệt hoặc mạng không theo kịp thì chuyển sang Low-Latency HLS, trễ khoảng 1,5 giây. Camera đang hiện trong danh sách được mở sẵn, tối đa 8 camera, để bấm vào là có hình. Hình được chuyển nguyên bản, không nén lại, nên tốn rất ít CPU. Hình từ camera do chương trình Rust `bv-camera` (`server/camera/`) nhận; camera nào nó không đọc được thì ffmpeg nhận thay, và ffmpeg cũng đổi tiếng G.711 sang AAC. Giới hạn nằm ở đường mạng: 10 người xem hình 4 Mbps từ ngoài nhà cần 40 Mbps tải lên. Khi mạng yếu, ứng dụng tự chuyển sang hình nhẹ của camera. Proxy phía trước cần HTTP/2, Caddy đã có sẵn.

### Kubernetes

Sửa tên miền trong `deploy/k8s/settings.env` và `deploy/k8s/ingress.yaml`, thêm ingress class và chứng chỉ TLS của cụm, rồi chạy:

```sh
kubectl create namespace buddy-vision
kubectl -n buddy-vision create secret generic buddy-vision \
  --from-literal=BV_SECRET_KEY="$(openssl rand -base64 32)" \
  --from-literal=POSTGRES_PASSWORD="$(openssl rand -hex 24)" \
  --from-literal=GOOGLE_CLIENT_ID=... --from-literal=GOOGLE_CLIENT_SECRET=...
kubectl apply -k deploy/k8s
# In khoá ra để cất một bản sao ở nơi an toàn
kubectl -n buddy-vision get secret buddy-vision -o jsonpath='{.data.BV_SECRET_KEY}' | base64 -d
```

`kubectl delete namespace buddy-vision` xoá cả dữ liệu và khoá.

Ảnh `ghcr.io/luongminhphu/buddy-vision` được CI đẩy lên sau mỗi lần `main` qua kiểm thử, với tag `latest` và mã commit, cho amd64 và arm64. Nên đặt mã commit làm tag trong `kustomization.yaml`. Chỉ chạy một bản sao máy chủ vì hình trực tiếp nằm trong bộ nhớ của nó.

### Cơ sở dữ liệu và sao lưu

Dữ liệu nằm trong PostgreSQL 19, chạy cạnh máy chủ trong một container riêng. Muốn dùng PostgreSQL có sẵn, hãy đặt `BV_DATABASE_URL`.

Máy chủ tự sao lưu lúc 3 giờ sáng và giữ 7 bản. Trong *Cài đặt*, *Máy chủ*, *Sao lưu*, quản trị viên đổi lịch và số bản giữ lại, khôi phục một bản, hoặc tải một file có mật khẩu về máy khác. File này mở được cả trên máy chủ mới có `BV_SECRET_KEY` khác. Các bản trên máy chủ nằm cùng ổ đĩa với dữ liệu, nên hãy gửi thêm lên cloud hoặc giữ một file tải về. Bản sao lưu không có ảnh sự kiện, ảnh người camera vừa thấy và số liệu giám sát.

**Sao lưu trên cloud** (`server/cloud.go`): quản trị viên kết nối Google Drive, OneDrive hoặc một kho S3 (Cloudflare R2, Backblaze B2, Amazon S3...) ngay trong app, rồi đặt một mật khẩu. Theo lịch sao lưu, máy chủ gửi thêm một bản mã hoá bằng mật khẩu đó, kiểm tra file đã lên đủ, rồi mới xoá bản cũ vượt quá số bản giữ lại. Không gửi được thì máy chủ thử lại mỗi giờ và báo cho quản trị viên. Google Drive dùng chung client với Đăng nhập Google; cần bật Google Drive API và bấm Publish app một lần ở trang của Google, app có nút mở đúng trang. Khi máy chủ hỏng, cài máy mới, kết nối cùng tài khoản, bấm *Khôi phục* và nhập mật khẩu: không cần `BV_SECRET_KEY` cũ.

Giữ một bản sao `BV_SECRET_KEY` ở nơi an toàn. Mất khoá này là mất mật khẩu camera đã lưu và các bản sao lưu trên máy chủ, chỉ còn file đã tải về và các bản trên cloud dùng được, vì chúng mở bằng mật khẩu riêng.

### Mất ứng dụng xác thực

Quản trị viên khác có thể đặt lại trong Cài đặt, Người dùng. Nếu không còn ai:

```sh
docker compose exec server buddy-vision reset-mfa you@gmail.com
kubectl -n buddy-vision exec deploy/buddy-vision -- buddy-vision reset-mfa you@gmail.com   # Kubernetes
```

## 3. Trợ lý nhà và Giữ nhà

Quản trị viên nhập API key và chọn model trong Cài đặt. Cách khác là đặt `ANTHROPIC_API_KEY` trong `.env`. Mỗi lần hỏi, máy chủ gửi một ảnh từ camera tới dịch vụ đó. `BV_AI_MODEL` chọn mô hình rẻ hơn. Để ảnh không rời khỏi nhà, hãy trỏ `ANTHROPIC_BASE_URL` tới Ollama với một mô hình đọc được ảnh. AI có thể nhầm, nên đừng dùng thay cho báo động.

Giữ nhà dùng cùng dịch vụ này. Trong khoảng giờ bạn đặt, mỗi cửa hoặc đèn tốn 12 lần hỏi mỗi giờ, nên hãy đặt khoảng giờ ngắn hoặc chọn mô hình rẻ. Lời nhắc giao hàng chỉ hỏi khi camera thấy chuyển động, nhiều nhất 3 phút một lần. Lời nhắc "Có người" dùng tính năng của camera và không cần AI. Khoảng giờ theo `TZ` của máy chủ.

**Thông báo qua trình duyệt** không cần cấu hình hay tài khoản nào. Mỗi người vào *Cài đặt*, *Thông báo*, *Trên thiết bị này* và bật *Báo khi trong nhà có việc*. Trên iPhone và iPad, trước đó hãy bấm *Chia sẻ*, *Thêm vào MH chính* rồi mở Buddy Vision từ biểu tượng mới. Máy chủ cần gửi được HTTPS ra Internet tới dịch vụ thông báo của Google, Apple, Mozilla hoặc Microsoft. Nội dung được mã hoá, các dịch vụ đó không đọc được. Nếu đổi `BV_SECRET_KEY`, mọi người cần tắt rồi bật lại.

**Thông báo trong ứng dụng iPhone** cần tài khoản Apple Developer. Tạo một khoá Apple Push Notifications service (tệp `.p8`) rồi đặt `BV_APNS_KEY`, `BV_APNS_KEY_ID` và `BV_APNS_TEAM_ID`. Nếu đổi bundle ID, đặt thêm `BV_APNS_TOPIC`. Mỗi người bật trong *Cài đặt*, *Thông báo* của ứng dụng; chạm vào thông báo sẽ mở đúng camera. Khi chưa có khoá, cảnh báo vẫn hiện trong ứng dụng và trên web.

**Ảnh sự kiện**: khi camera báo có người, xe hay chuyển động, máy chủ lưu một ảnh lúc đó. Máy chủ giữ các ảnh mới nhất trong khoảng 600 MB và tự xoá ảnh cũ hơn. Máy chủ cũng kiểm tra kết nối tới từng camera mỗi 30 giây và báo trong ứng dụng khi camera mất kết nối hoặc không gửi được sự kiện. Mọi thiết bị đã bật thông báo nhận tin khi camera mất kết nối khoảng 2 phút và khi camera hoạt động lại, nhiều nhất mỗi giờ một lần cho một camera. Khi mạng internet hoặc điện của chính máy chủ bị mất, máy chủ không gửi thông báo được.

**Đồ đang phơi gặp mưa**: lời nhắc này hỏi AI mỗi 15 phút xem có đồ đang phơi không, và mỗi 3 phút xem có mưa không khi đồ đang ở ngoài, nhiều nhất 250 lần mỗi ngày. Hết lượt thì app báo đã ngừng canh. App chỉ biết khi mưa đã rơi, và có thể không thấy mưa khi trời tối.

**Rewind**: mỗi lần tìm xem nhiều nhất 60 hình đã ghi và dừng sau 5 phút. Máy chủ cắt phần hình quanh chỗ đã khoanh rồi gửi cho AI so sánh, không lưu các hình này xuống đĩa. Người vận hành và quản trị viên dùng được, trên những camera họ được xem.

**Gán tên**: người vận hành đặt tên cho người, xe, vật nuôi hoặc đồ vật ngay trên ảnh sự kiện. Nếu bật gợi ý cho một tên, AI so ảnh sự kiện mới với ảnh đã gán và ghi "Có thể là", rồi chờ người xác nhận. Mỗi sự kiện như vậy tốn một lần hỏi AI. Người chỉ được so theo quần áo và dáng, với ảnh trong 18 giờ gần nhất, dịch vụ AI không so khuôn mặt. Ảnh đã gán được giữ tối đa 40 ảnh cho mỗi tên và không bị xoá theo ảnh sự kiện.

**Nhận ra người** (`server/people.go`, `server/face`): camera nào có chuyển động thì máy chủ tự tìm người trong ảnh, kể cả khi camera không có tính năng này, rồi gom ảnh của cùng một người ở trang *Nhận diện*. Đặt tên một lần thì app nhận ra người đó theo quần áo trong 18 giờ. Muốn lâu hơn, app nhớ khuôn mặt khi người đó đồng ý, trẻ em thì cần bố mẹ đồng ý. App chỉ giữ dãy số đã mã hoá, không giữ khuôn mặt người lạ. Mọi ảnh được xử lý ngay trên máy chủ. Trong *Tự động hoá*, tên dùng được ở *Nhận ra ai*, *Thấy người chưa quen* và *Ai vừa được thấy*. App có thể nhầm, nhất là khi xa, tối, quay lưng hoặc mặc giống nhau. Tắt hoặc chọn camera ngay ở trang đó. App học dần (`server/learn.go`): khuôn mặt được xác nhận, hoặc giống rất chắc với ảnh do người dùng xác nhận, được nhớ thêm. Khuôn mặt app tự học không bao giờ là căn cứ để học tiếp. Dáng và quần áo của người đã đặt tên được giữ 90 ngày dưới dạng số đã mã hoá (`subject_looks`), chỉ để gợi ý tên, và mất khi xoá tên. Số % cạnh mỗi tên app đoán và tỉ lệ từng tuần tính từ các lần bấm *Đúng* hoặc *Không phải* (`people_answers`), không phải từ độ giống của mô hình. Quản trị viên đánh dấu tên của mình là *Tôi* (`server/me.go`): khi chắc chắn chỉ có họ, lời nhắc có người và luồng tự động không cảnh báo. Còn nghi ngờ thì vẫn cảnh báo. *Thấy người chưa quen* canh được mọi camera trong nhà hoặc mọi camera ngoài trời, báo ngay hoặc chỉ khi người đó quanh quẩn đủ số phút (`server/stranger.go`). Khi có luồng chờ đủ số phút, máy chủ tự nhìn lại camera mỗi 2 phút, vì người đứng yên không tạo ra chuyển động.

**Đi từ camera này sang camera khác**: lời nhắc này báo khi có người ở camera A rồi có người ở camera B trong số phút bạn đặt. Khi có AI, máy chủ so thêm quần áo. Khi không có AI, máy chủ chỉ dựa vào thời gian nên có thể báo nhầm hai người khác nhau.

**Chẩn đoán**: quản trị viên bật trong *Cài đặt*, *Máy chủ*, *Chẩn đoán*, rồi làm theo ba bước ngay ở đó trên máy tính sẽ dùng Claude, không phải trên máy chủ. Lệnh tự cài Claude Code nếu thiếu, và trang tự báo khi đã kết nối. Claude đọc lỗi, tốc độ xử lý, cơ sở dữ liệu và tình trạng camera qua MCP tại `/mcp` (`server/diagnose.go`), không đổi được gì. Hình, tên, địa chỉ, mật khẩu, câu hỏi và lịch sử xem không được gửi đi. Phần này tắt sẵn, mã kết nối dùng được 30 ngày và gỡ được bất cứ lúc nào. Lỗi và tốc độ được đếm từ lần khởi động gần nhất của máy chủ.

## 4. Ứng dụng iOS

Mở `ios/BuddyVision.xcodeproj` bằng Xcode 27, chọn Team và chạy. Ứng dụng cần iOS 26 trở lên. Team miễn phí không dùng được thông báo đẩy, hãy xoá mục Push Notifications và Time Sensitive Notifications trong *Signing & Capabilities* nếu Xcode báo lỗi. Bấm **Xem nhà mẫu** ở màn hình đăng nhập để dùng thử mà không cần máy chủ.

Trước khi gửi lên App Store:

- Cần tài khoản Apple Developer, chính sách quyền riêng tư, và đổi bundle ID nếu muốn.
- Quy định 4.8 của App Review có thể đòi thêm Sign in with Apple khi ứng dụng chỉ có Google và Entra ID.
- Hãy đưa cho người duyệt một tài khoản thử hoặc chỉ họ tới **Xem nhà mẫu**.

## Phát triển

```sh
docker run -d --name buddy-test -e POSTGRES_PASSWORD=test -p 127.0.0.1:5432:5432 postgres:19-alpine
cd server/camera && cargo test # cần Rust, https://rustup.rs
cd server && go vet ./... && go test -race ./... && node --test room.test.mjs i18n.test.mjs globals.test.mjs
cd ios && xcodebuild test -scheme BuddyVision -destination 'platform=iOS Simulator,name=iPhone 17 Pro Max'
```

CI chạy cả hai và lưu ảnh chụp từng màn hình trong artifact `screens`. Máy chủ và iPhone có hai quy trình riêng, chỉ chạy khi phần đó thay đổi.

Quy trình của máy chủ chạy kiểm thử, phần Rust và dựng ảnh song song trên amd64 và arm64. Mã trên nhánh được kiểm thử sau khi ghép thử với `main` mới nhất. Chỉ khi tất cả đều đạt trên `main` thì ảnh mới mang mã commit, tức là máy ở nhà mới thấy có bản mới. Phần không đổi được lấy lại từ tag `cache-amd64` và `cache-arm64`.
