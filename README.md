# Buddy Vision

Ứng dụng iOS quản lý camera của mọi hãng hỗ trợ ONVIF trên một giao diện, cùng máy chủ tự cài đặt bằng Docker hoặc Kubernetes.

- **Bản đồ nhà 3D sống**: quét nhà bằng LiDAR hoặc nhập kích thước phòng, đặt camera vào mô hình, khu vực có chuyển động sẽ sáng lên.
- **Trợ lý Nhà**: hỏi "Cổng đã đóng chưa?" và nhận câu trả lời từ ảnh camera. Tính năng này tắt cho tới khi bạn cấu hình dịch vụ AI.
- **Cơ bản**: xem trực tiếp, chụp ảnh, xoay, phóng to, vị trí lưu sẵn. Màn hình này giống nhau cho mọi camera.
- **Nâng cao**: tuỳ chọn riêng mà từng camera báo là có. Hikvision, Annke, Dahua và TP-Link VIGI có thêm công tắc cho tính năng AI trên camera.

| Quyền | Người xem | Người vận hành | Quản trị viên |
| --- | --- | --- | --- |
| Xem trực tiếp, sự kiện, bản đồ | Có | Có | Có |
| Xoay camera, chỉnh hình ảnh, hỏi Trợ lý Nhà | | Có | Có |
| Luồng video, tính năng AI của camera, rơ-le, khởi động lại | | | Có |
| Thêm camera, sửa bản đồ, người dùng | | | Có |

## 1. Chuẩn bị đăng nhập

Bạn cần một tên miền thật có HTTPS, ví dụ `camera.example.com`. Google không nhận địa chỉ IP hay đuôi `.local`. Tên miền có thể trỏ tới địa chỉ nội bộ như `192.168.1.10`.

**Google**: tạo OAuth client loại *Web application* trong Google Cloud Console, với redirect URI `https://<tên miền>/auth/google/callback`.

**Entra ID**: tạo App registration loại Web, với redirect URI `https://<tên miền>/auth/entra/callback`, rồi tạo client secret. Trong *Token configuration*, thêm optional claim `amr` cho ID token để máy chủ biết người dùng đã qua MFA của Microsoft.

**MFA**: Google không cho ứng dụng biết người dùng đã qua MFA hay chưa. Vì vậy máy chủ luôn hỏi thêm mã 6 số từ ứng dụng xác thực. Tài khoản Entra chỉ được bỏ qua bước này khi token xác nhận đã qua MFA.

## 2. Cài máy chủ

Máy chủ phải vào được mạng của camera.

### Docker (Linux)

```sh
cd deploy/docker
cp .env.example .env     # điền tên miền, khoá và thông tin đăng nhập
docker compose up -d --build
```

Caddy tự xin chứng chỉ HTTPS. Cách mặc định cần cổng 80 hoặc 443 vào được từ Internet. Nếu chỉ dùng trong nhà, hãy cấu hình DNS challenge hoặc chứng chỉ riêng trong `Caddyfile`.

### Kubernetes

Sửa tên miền trong `deploy/k8s/settings.env` và `deploy/k8s/ingress.yaml`, thêm ingress class và chứng chỉ TLS của cụm, rồi chạy:

```sh
kubectl create namespace buddy-vision
kubectl -n buddy-vision create secret generic buddy-vision \
  --from-literal=BV_SECRET_KEY="$(openssl rand -base64 32)" \
  --from-literal=GOOGLE_CLIENT_ID=... --from-literal=GOOGLE_CLIENT_SECRET=...
kubectl apply -k deploy/k8s
```

Ảnh `ghcr.io/luongminhphu/buddy-vision` được CI đẩy lên khi có tag `v*`. Trước đó, hãy tự build từ thư mục `server` và đổi tên ảnh trong `kustomization.yaml`. Chỉ chạy một bản sao vì dữ liệu nằm trong SQLite.

Giữ một bản sao `BV_SECRET_KEY` ở nơi an toàn. Mất khoá này là mất mật khẩu camera đã lưu.

### Mất ứng dụng xác thực

Quản trị viên khác có thể đặt lại trong Cài đặt, Người dùng. Nếu không còn ai:

```sh
docker compose exec server buddy-vision reset-mfa google:you@gmail.com
```

## 3. Trợ lý Nhà

Đặt `ANTHROPIC_API_KEY` để bật. Mỗi lần hỏi, máy chủ gửi một ảnh từ camera tới dịch vụ đó. `BV_AI_MODEL` chọn mô hình rẻ hơn. Để ảnh không rời khỏi nhà, hãy trỏ `ANTHROPIC_BASE_URL` tới Ollama với một mô hình đọc được ảnh. AI có thể nhầm, nên đừng dùng thay cho báo động.

## 4. Ứng dụng iOS

Mở `ios/BuddyVision.xcodeproj` bằng Xcode 27, chọn Team và chạy. Ứng dụng cần iOS 26 trở lên. Bấm **Xem nhà mẫu** ở màn hình đăng nhập để dùng thử mà không cần máy chủ.

Trước khi gửi lên App Store:

- Cần tài khoản Apple Developer, chính sách quyền riêng tư, và đổi bundle ID nếu muốn.
- Quy định 4.8 của App Review có thể đòi thêm Sign in with Apple khi ứng dụng chỉ có Google và Entra ID.
- Hãy đưa cho người duyệt một tài khoản thử hoặc chỉ họ tới **Xem nhà mẫu**.

## Phát triển

```sh
cd server && go vet ./... && go test -race ./...
cd ios && xcodebuild test -scheme BuddyVision -destination 'platform=iOS Simulator,name=iPhone 17 Pro Max'
```

CI chạy cả hai và lưu ảnh chụp từng màn hình trong artifact `screens`.
