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

## Mỗi tính năng mới phải có trợ giúp bằng hình

Người dùng ít đọc chữ. Thêm một tính năng, hoặc đổi cách dùng một tính năng, thì viết luôn trợ giúp trong cùng lần đưa vào `main`, không để lại làm sau:

1. **Mẹo nhanh**: một hoặc hai câu ngắn ở nút "?" ngay cạnh tính năng, qua `helpLink('<id>')`.
2. **Chủ đề trong Trợ giúp**: thêm vào `HELP` trong `server/web/guide.js`, đúng nhóm, 2 đến 6 hình, mỗi hình một câu. Hình vẽ bằng các mảnh có sẵn trong file đó (`page`, `row`, `press`, `seen`, `phone`...), cùng phong cách với các chủ đề cũ.
3. **Nói cả giới hạn**: điều tính năng không làm được, hoặc có thể nhầm, nằm ở `note`.
4. **Hai ngôn ngữ**: tiếng Việt trong code, tiếng Anh trong `server/web/en.json`.
5. **iPhone**: cùng chủ đề, cùng lời trong `ios/BuddyVision/Guide.swift`, hình vẽ lại bằng `node ios/pictures.mjs`. Nếu phần iPhone do luồng khác làm thì bàn giao rõ chủ đề nào mới.

Hình luôn dùng dữ liệu mẫu, không bao giờ dùng ảnh thật trong nhà, vì repo công khai. Trước khi coi là xong, mở trang Trợ giúp ở cỡ máy tính và điện thoại, nền sáng và nền tối, xem chữ trong hình có bị tràn không.
