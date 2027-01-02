import CoreImage.CIFilterBuiltins
import UIKit
import XCTest

private extension XCUIElement {
    /// Apple's own wait first sleeps for a second, also for what is already there. With some 200 waits that is minutes.
    @MainActor func appears(within seconds: TimeInterval) -> Bool { exists || waitForExistence(timeout: seconds) }
}

/// Walks through the demo home, which needs no server, and keeps a picture of each screen.
final class DemoTests: XCTestCase {
    override func setUp() async throws { continueAfterFailure = true }

    @MainActor
    private func launch(_ arguments: String...) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = arguments + ["-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launch()
        return app
    }

    /// Opens one part of the settings, from their list.
    @MainActor
    private func setting(_ part: String, _ app: XCUIApplication) {
        let pages = ["Cá nhân hoá": ["Giao diện", "Sắp xếp"], "Tài khoản": ["Hồ sơ", "Người dùng", "Đăng nhập", "Nhật ký hoạt động"], "Thông báo": ["Trên thiết bị này", "Lời nhắc", "Kênh cảnh báo"],
                     "Tự động hoá": ["Tự động hoá", "Thời tiết hôm nay", "An toàn cho bé"], "Địa điểm": ["Quy tắc", "Hoạt động thường nhật"], "Thiết bị": ["Thiết bị thông minh", "Router", "Imou", "Firmware"],
                     "AI": ["Dịch vụ AI", "Chip AI"], "Máy chủ": ["Cập nhật", "Sao lưu", "Nhật ký lỗi", "Chẩn đoán"]]
        guard let page = pages.first(where: { $0.value.contains(part) }) else { return XCTFail("no page has \(part)") }
        row(page.key, app).tap()
        guard part != page.value[0] else { return }
        let chip = app.buttons[part].firstMatch, strip = app.buttons[page.value[0]].firstMatch
        if !chip.appears(within: 5) { row(page.key, app).tap() } // the list was still coming back
        if !chip.appears(within: 5) { shot("no-\(part)"); return XCTFail("\(part) is not there") }
        let y = strip.frame.midY, from = app.coordinate(withNormalizedOffset: .zero)
        for _ in 0 ..< 5 where chip.frame.maxX > app.frame.width { from.withOffset(CGVector(dx: 330, dy: y)).press(forDuration: 0.05, thenDragTo: from.withOffset(CGVector(dx: 80, dy: y))) }
        chip.tap()
    }

    @MainActor
    private func flip(_ name: String, _ app: XCUIApplication) {
        XCTAssertTrue(app.switches[name].appears(within: 5))
        app.switches[name].switches.firstMatch.tap()
    }

    /// A row whose label goes on with its details.
    @MainActor
    private func row(_ name: String, _ app: XCUIApplication) -> XCUIElement {
        let row = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", name)).firstMatch
        _ = row.appears(within: 2)
        for i in 0 ..< 6 where !row.exists || !row.isHittable { if i < 3 { app.swipeUp() } else { app.swipeDown() } } // a long list makes only the rows on screen
        return row
    }

    /// Scrolls the list under a camera's picture, where a swipe from the middle of the screen starts above it.
    @MainActor
    private func dig(_ thing: XCUIElement, _ app: XCUIApplication) {
        let list = app.collectionViews.firstMatch
        for _ in 0 ..< 8 where !thing.exists || !thing.isHittable {
            list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.7)).press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.3)), withVelocity: .slow, thenHoldForDuration: 0.2)
        }
    }

    /// A row of a title and a figure is one element, which tells the figure as its value.
    @MainActor
    private func said(_ text: String, _ app: XCUIApplication) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", text, text)).firstMatch
    }

    @MainActor
    private func shot(_ name: String) {
        let picture = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        picture.name = name
        picture.lifetime = .keepAlways
        add(picture)
    }

    @MainActor
    func testLoginRejectsPlainHTTP() {
        let app = launch()
        shot("01-login")
        app.textFields.firstMatch.tap()
        app.textFields.firstMatch.typeText("http://camera.local")
        app.buttons["Tiếp tục"].firstMatch.tap()
        XCTAssertTrue(app.alerts["Chưa làm được"].appears(within: 5))
    }

    @MainActor
    func testMapEditorAlone() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Sửa bản đồ"].appears(within: 20))
        app.buttons["Sửa bản đồ"].tap()
        XCTAssertTrue(app.navigationBars["Sửa bản đồ"].appears(within: 5))
        sleep(6)
        shot("30-editor-first")
        app.sliders.firstMatch.adjust(toNormalizedSliderPosition: 0.2)
        sleep(3)
        shot("31-editor-moved")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.35)).press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.7, dy: 0.35)))
        sleep(2)
        shot("39-editor-turned")
    }

    @MainActor
    func testEveryScreen() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Trợ lý nhà"].appears(within: 20))
        sleep(3) // the 3D view draws its first frames
        shot("02-home")
        app.buttons["Để tôi lo"].tap()
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Bạn đang lo việc này'")).firstMatch.appears(within: 5))
        shot("16-home-taken")
        app.buttons["Mở bản đồ lớn để xoay"].tap()
        XCTAssertTrue(app.buttons["Thu nhỏ bản đồ"].appears(within: 5))
        sleep(2)
        shot("19-map-large")
        let map = app.scrollViews.firstMatch
        map.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.4)).press(forDuration: 0.05, thenDragTo: map.coordinate(withNormalizedOffset: CGVector(dx: 0.7, dy: 0.4)))
        sleep(1)
        shot("37-map-large-turned")
        app.buttons["Thu nhỏ bản đồ"].tap()

        app.swipeUp()
        sleep(1)
        shot("15-home-lower")
        app.swipeDown()
        app.buttons["Trợ lý nhà"].tap()
        XCTAssertTrue(app.navigationBars["Trợ lý nhà"].appears(within: 5))
        shot("03-assistant")
        app.buttons["Xong"].firstMatch.tap()

        app.buttons["Sửa bản đồ"].tap()
        XCTAssertTrue(app.navigationBars["Sửa bản đồ"].appears(within: 5))
        sleep(6)
        shot("04-map-editor")
        app.buttons["Huỷ"].firstMatch.tap()

        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.navigationBars["Camera"].appears(within: 5))
        sleep(1)
        shot("05-cameras")

        app.buttons["Thêm camera"].firstMatch.tap()
        XCTAssertTrue(row("Tự nhập địa chỉ", app).exists)
        XCTAssertFalse(app.staticTexts["ANNKE C800"].exists) // nothing is scanned before the person asks
        shot("98-add-ways")
        row("Tự nhập địa chỉ", app).tap()
        XCTAssertTrue(app.textFields["192.168.1.20"].appears(within: 5))
        row("Cách khác", app).tap()
        row("Tự tìm trong mạng", app).tap()
        XCTAssertTrue(app.staticTexts["ANNKE C800"].appears(within: 5))
        shot("06-add-cameras")
        app.textFields["192.168.1.20"].tap()
        if !app.keyboards.firstMatch.appears(within: 5) { app.textFields["192.168.1.20"].tap() } // cameras still coming in moved it
        app.textFields["192.168.1.20"].typeText("192.168.1")
        app.buttons["Thêm vào danh sách"].tap()
        XCTAssertTrue(app.alerts["Chưa làm được"].appears(within: 5))
        app.alerts.buttons["Đóng"].tap()
        app.buttons["Đóng"].firstMatch.tap()

        app.staticTexts["Phòng khách"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Phóng to"].appears(within: 5))
        shot("07-camera-basic")
        app.descendants(matching: .any)["Hình camera"].firstMatch.doubleTap()
        let enlarged = app.buttons["Phóng hình, đang 2×"]
        XCTAssertTrue(enlarged.appears(within: 5))
        shot("29-camera-enlarged")
        enlarged.tap()
        XCTAssertTrue(enlarged.waitForNonExistence(timeout: 5))
        app.navigationBars.buttons.firstMatch.tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        app.buttons["Nâng cao"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Quét lại"].appears(within: 5))
        shot("08-camera-advanced")
        app.buttons["Quét lại"].tap()
        let fence = app.switches["Vượt hàng rào ảo"]
        dig(fence, app)
        XCTAssertTrue(fence.exists)

        app.tabBars.buttons["Sự kiện"].tap()
        XCTAssertTrue(app.navigationBars["Sự kiện"].appears(within: 5))
        shot("09-events")
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Có người")).firstMatch.tap()
        XCTAssertTrue(app.buttons["Xem trực tiếp"].appears(within: 5))
        sleep(1)
        shot("20-event")
        app.buttons["Xem đoạn này"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Về trực tiếp"].appears(within: 10))
        sleep(1)
        shot("72-event-replay")
        app.buttons["Đóng"].firstMatch.tap()
        app.buttons["Xong"].firstMatch.tap()

        app.tabBars.buttons["Cài đặt"].tap()
        sleep(1)
        shot("22-settings")
        setting("Người dùng", app)
        XCTAssertTrue(app.staticTexts["An"].appears(within: 5))
        shot("10-users")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Router", app)
        row("Camera gửi tới nước nào", app).tap()
        XCTAssertTrue(app.staticTexts["Cài đặt trong router"].appears(within: 5))
        shot("80-flows")
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        setting("Chẩn đoán", app)
        XCTAssertTrue(app.buttons["Gửi trang này sang máy tính"].appears(within: 5))
        XCTAssertTrue(app.staticTexts["Đã kết nối"].exists)
        shot("81-diagnosis")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Firmware", app)
        XCTAssertTrue(app.buttons["Nâng cấp Cổng"].appears(within: 5))
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Có bản mới 2.840.0000'")).firstMatch.exists)
        XCTAssertFalse(app.buttons["Nâng cấp Sân trước"].exists) // the server cannot fetch that one
        shot("75-firmware")
        app.buttons["Nâng cấp Cổng"].tap()
        XCTAssertTrue(app.buttons["Xác nhận nâng cấp"].appears(within: 5))
        XCTAssertFalse(app.buttons["Xác nhận nâng cấp"].isEnabled) // not before the tick
        app.switches.firstMatch.switches.firstMatch.tap()
        XCTAssertTrue(app.buttons["Xác nhận nâng cấp"].isEnabled)
        shot("76-upgrade")
        app.buttons["Xác nhận nâng cấp"].tap()
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Đã nâng cấp từ V5.7.15'")).firstMatch.appears(within: 10))
        app.navigationBars.buttons.firstMatch.tap()
        setting("Nhật ký hoạt động", app)
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Đang xem Cổng'")).firstMatch.appears(within: 10))
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Đổi vai trò: An'")).firstMatch.exists)
        shot("71-activity")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Lời nhắc", app)
        XCTAssertTrue(app.buttons["Thêm lời nhắc"].appears(within: 5))
        shot("17-guard")
        app.buttons["Thêm lời nhắc"].tap()
        XCTAssertTrue(app.navigationBars["Thêm lời nhắc"].appears(within: 5))
        shot("18-guard-form")
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        setting("Sắp xếp", app)
        XCTAssertTrue(app.switches["Trợ lý nhà"].appears(within: 5))
        shot("14-arrange")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Dịch vụ AI", app)
        XCTAssertTrue(app.buttons["Thử và lưu"].appears(within: 5))
        shot("50-ai")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Giao diện", app)
        XCTAssertTrue(app.buttons["Chọn logo"].appears(within: 5))
        shot("58-look")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Hồ sơ", app)
        XCTAssertTrue(app.buttons["Gỡ passkey Laptop"].appears(within: 5))
        shot("70-account")
        app.navigationBars.buttons.firstMatch.tap()
        setting("Kênh cảnh báo", app)
        row("Discord", app).tap()
        XCTAssertTrue(app.buttons["Gửi thử và lưu"].appears(within: 5))
        let address = app.textFields.firstMatch.exists ? app.textFields.firstMatch : app.textViews.firstMatch // it grows with its text
        address.tap()
        address.typeText("https://discord.example.com/x")
        app.buttons["Gửi thử và lưu"].tap()
        XCTAssertTrue(app.switches["Gửi cảnh báo tới đây"].appears(within: 5))
        shot("59-channel")

        app.tabBars.buttons["Trợ giúp"].tap()
        XCTAssertTrue(app.navigationBars["Trợ giúp"].appears(within: 5))
        shot("51-help")
        app.tabBars.buttons["Nhà"].tap()
        app.buttons["Nền tối"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Nền sáng"].appears(within: 5))
        app.tabBars.buttons["Trợ giúp"].tap()
        shot("52-help-dark")
        app.buttons["Camera mất kết nối"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Xem camera có điện không."].appears(within: 5))
        shot("82-help-topic")
        app.navigationBars.buttons.firstMatch.tap()
        let find = app.searchFields.firstMatch
        XCTAssertTrue(find.appears(within: 5))
        find.tap()
        find.typeText("nang cap")
        XCTAssertTrue(app.buttons["Nâng cấp firmware camera"].appears(within: 5))
        XCTAssertFalse(app.buttons["Camera mất kết nối"].exists)
        app.buttons["Nâng cấp firmware camera"].tap()
        app.swipeUp()
        app.buttons["Mở Firmware"].tap()
        let tip = app.buttons["Giải thích: Nâng cấp firmware camera"]
        XCTAssertTrue(tip.appears(within: 5))
        tip.tap()
        XCTAssertTrue(app.buttons["Xem hình hướng dẫn"].appears(within: 5))
        shot("83-tip")
        app.buttons["Xem hình hướng dẫn"].tap()
        XCTAssertTrue(app.buttons["Xong"].appears(within: 5))
        shot("84-tip-pictures")
        app.buttons["Xong"].tap()
    }

    /// The sun hours of two places, and drawing a third.
    @MainActor
    func testWeather() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Sân trước"].firstMatch.appears(within: 10))
        app.staticTexts["Sân trước"].firstMatch.tap()
        // The camera only shows it, short drags so that the hours are not scrolled past.
        let link = app.buttons["Sửa trong Tự động hoá"], list = app.collectionViews.firstMatch
        for _ in 0 ..< 8 where !(link.exists && link.isHittable && link.frame.maxY < app.tabBars.firstMatch.frame.minY) {
            list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.6)).press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.35)), withVelocity: .slow, thenHoldForDuration: 0.2)
        }
        shot("40-sun")
        link.tap()
        let edit = app.buttons["Sửa vùng nắng ở Sân trước"]
        XCTAssertTrue(edit.appears(within: 5))
        XCTAssertTrue(app.staticTexts["Còn nắng khoảng 2 giờ 30 phút"].exists)
        shot("43-weather-page")
        edit.tap()
        let add = app.buttons["Thêm vùng"]
        XCTAssertTrue(add.appears(within: 5))
        add.tap()
        let box = app.descendants(matching: .any)["Vùng Chậu cây"].firstMatch
        XCTAssertTrue(box.appears(within: 5))
        let before = box.frame
        box.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.5)).press(forDuration: 0.1, thenDragTo: box.coordinate(withNormalizedOffset: CGVector(dx: 0.6, dy: 0.7)))
        XCTAssertGreaterThan(box.frame.minX, before.minX + 10)
        shot("41-sun-draw")
        app.buttons["Xoá vùng Chỗ để xe"].tap()
        XCTAssertTrue(app.descendants(matching: .any)["Vùng Chỗ để xe"].firstMatch.waitForNonExistence(timeout: 5))
        app.buttons["Lưu"].tap()
        XCTAssertTrue(app.staticTexts["Gần đây chỗ này không có nắng"].appears(within: 5))
        shot("42-weather")
        app.swipeDown()
        app.buttons["Tuỳ chọn cho Dây phơi"].tap()
        app.buttons["Sửa"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Nhìn mưa từ"].firstMatch.appears(within: 5))
        shot("36-guard-rain")
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        // Indoors there is neither sun nor rain, and what stops is said first.
        app.buttons["Quản lý camera"].tap()
        app.buttons["Xếp vào trong nhà"].tap()
        let asking = app.alerts["Xếp vào trong nhà?"]
        XCTAssertTrue(asking.appears(within: 5))
        shot("111-indoor-asked")
        asking.buttons["Xếp vào trong nhà"].tap()
        XCTAssertTrue(link.waitForNonExistence(timeout: 5))
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Phòng khách"].firstMatch.appears(within: 5))
        app.staticTexts["Phòng khách"].firstMatch.tap()
        app.buttons["Quản lý camera"].tap()
        app.buttons["Xếp vào trong nhà"].tap()
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Sửa khu vực"].firstMatch.tap()
        // Several cameras at once, and who sees more by it is said first.
        let all = app.buttons["Chọn tất cả"]
        for _ in 0 ..< 6 where !(all.exists && all.isHittable) { app.collectionViews.firstMatch.swipeUp(velocity: .slow) }
        all.tap()
        XCTAssertTrue(app.staticTexts["Đã chọn 3 camera"].appears(within: 5))
        shot("113-several")
        app.collectionViews.firstMatch.swipeUp(velocity: .slow)
        row("Khu vực", app).tap()
        let outside = app.buttons.matching(identifier: "Ngoài trời")
        XCTAssertTrue(outside.element(boundBy: 1).appears(within: 5)) // the button of the page, and the menu's
        outside.allElementsBoundByIndex.last { $0.isHittable }?.tap()
        let move = app.buttons["Chuyển"]
        for _ in 0 ..< 3 where !move.isHittable { app.collectionViews.firstMatch.swipeUp(velocity: .slow) }
        move.tap()
        let access = app.alerts["Đổi người xem được camera?"]
        XCTAssertTrue(access.appears(within: 5))
        shot("118-several-asked")
        access.buttons["Chuyển"].tap()
        XCTAssertTrue(access.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Phòng khách, Ngoài trời")).firstMatch.appears(within: 5))
        shot("119-several-moved")
    }

    /// Two cameras at once, recordings, names on events, areas, and who may see what.
    @MainActor
    func testAreasNamesAndRecordings() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Cổng"].firstMatch.appears(within: 10))
        app.staticTexts["Cổng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Thêm khung nhỏ"].appears(within: 5))
        app.buttons["Thêm khung nhỏ"].tap()
        app.buttons["Phòng khách"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Phòng khách, hình nhỏ"].appears(within: 5))
        shot("23-two-cameras")
        app.buttons["Thêm khung nhỏ"].tap()
        app.buttons["Sân trước"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Sân trước, hình nhỏ"].appears(within: 5))
        shot("154-three-cameras")
        app.buttons["Đóng hình nhỏ Sân trước"].tap()
        XCTAssertFalse(app.buttons["Sân trước, hình nhỏ"].exists)
        app.buttons["Phòng khách, hình nhỏ"].tap()
        XCTAssertTrue(app.navigationBars["Phòng khách"].appears(within: 5))
        XCTAssertTrue(app.buttons["Cổng, hình nhỏ"].exists)
        app.buttons["Đóng hình nhỏ Cổng"].tap()
        XCTAssertFalse(app.buttons["Cổng, hình nhỏ"].exists)
        app.buttons["Xem lại"].tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].appears(within: 10))
        app.buttons["Ngày trước"].tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].appears(within: 10))
        app.buttons["Sự kiện sau"].tap()
        sleep(1)
        shot("24-playback")

        app.tabBars.buttons["Sự kiện"].tap()
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Có thể là Ba")).firstMatch.tap()
        XCTAssertTrue(app.buttons["Đúng"].appears(within: 5))
        shot("25-event-guess")
        app.buttons["Đúng"].tap()
        XCTAssertTrue(app.buttons["Bỏ tên Ba"].appears(within: 5))
        app.buttons["Xong"].firstMatch.tap()

        row("Nhận diện", app).tap()
        XCTAssertTrue(app.buttons["Đặt tên"].firstMatch.appears(within: 5))
        for _ in 0 ..< 6 where !app.staticTexts["Xe nhà"].exists { app.swipeUp() } // under the people just seen
        XCTAssertTrue(app.staticTexts["Xe nhà"].exists)
        shot("26-known")
        app.navigationBars.buttons.firstMatch.tap()
        app.tabBars.buttons["Camera"].tap()
        let areas = app.buttons["Sửa khu vực"]
        for _ in 0 ..< 3 where !areas.exists { app.navigationBars.buttons.firstMatch.tap() }
        areas.firstMatch.tap()
        XCTAssertTrue(app.buttons["Thêm khu vực"].appears(within: 5))
        shot("27-areas")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Người dùng", app)
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "1 khu vực")).firstMatch.tap()
        XCTAssertTrue(app.switches.matching(NSPredicate(format: "label CONTAINS %@", "Tầng 1")).firstMatch.appears(within: 5))
        shot("28-access")
    }

    @MainActor
    func testShareSnapshot() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Cổng"].firstMatch.appears(within: 10))
        app.staticTexts["Cổng"].firstMatch.tap()
        let take = app.buttons["Chụp ảnh"].firstMatch
        XCTAssertTrue(take.appears(within: 5))
        take.tap()
        let sheet = app.descendants(matching: .any).matching(NSPredicate(format: "identifier == 'ActivityListView' OR label CONTAINS '.jpg' OR label BEGINSWITH 'Cổng 20'")).firstMatch
        XCTAssertTrue(sheet.appears(within: 15))
        sleep(1)
        shot("155-share-snapshot")
    }

    @MainActor
    func testLockSpoke() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["homes"].appears(within: 10))
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        let shop = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Xưởng, ")).firstMatch
        XCTAssertTrue(shop.appears(within: 5))
        shop.tap()
        row("Xem chi tiết", app).tap()
        let menu = app.buttons["Tuỳ chọn cho Xưởng"].firstMatch
        XCTAssertTrue(menu.appears(within: 5))
        menu.tap()
        app.buttons["Khoá Spoke"].firstMatch.tap()
        XCTAssertTrue(said("không nối lại được", app).appears(within: 5))
        shot("156-lock-spoke")
        app.buttons["Khoá Spoke"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Đã khoá"].firstMatch.appears(within: 5))
        shot("157-spoke-locked")
        row("Mở khoá Spoke", app).tap()
        XCTAssertTrue(said("trong tay bạn", app).appears(within: 5))
    }

    @MainActor
    func testRewind() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Cổng"].firstMatch.appears(within: 10))
        app.staticTexts["Cổng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Rewind"].appears(within: 5))
        app.buttons["Rewind"].tap()
        let go = app.buttons["Chỗ này đổi từ lúc nào?"]
        XCTAssertTrue(go.appears(within: 5))
        app.buttons["Khung lớn hơn"].tap()
        shot("32-rewind")
        go.tap()
        XCTAssertTrue(app.buttons["Đồng ý"].appears(within: 5))
        shot("38-ai-consent")
        app.buttons["Đồng ý"].tap()
        XCTAssertTrue(app.buttons["Dừng"].appears(within: 5))
        sleep(3)
        shot("33-rewind-search")
        let open = app.buttons["Xem đoạn này"]
        XCTAssertTrue(open.appears(within: 40))
        shot("34-rewind-found")
        open.tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].appears(within: 10))
        shot("35-rewind-playing")
        app.buttons["Về kết quả Rewind"].tap()
        XCTAssertTrue(open.appears(within: 10))
    }

    @MainActor
    func testDarkAndLargeText() {
        var app = launch("-demo", "-dark")
        XCTAssertTrue(app.buttons["Trợ lý nhà"].appears(within: 20))
        sleep(3)
        shot("11-home-dark")
        app.tabBars.buttons["Camera"].tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        app.buttons["Nâng cao"].firstMatch.tap()
        sleep(1)
        shot("12-advanced-dark")
        app.tabBars.buttons["Nhà"].tap()
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Xưởng, ")).firstMatch.tap()
        XCTAssertTrue(said("Trả lời, 38 ms", app).appears(within: 5))
        sleep(1)
        shot("181-star-dark")
        app = launch("-demo", "-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityL")
        XCTAssertTrue(app.buttons["Trợ lý nhà"].appears(within: 20))
        sleep(3)
        shot("13-home-large-text")
    }

    @MainActor
    func testLockHidesTheHome() {
        let app = launch("-demo", "-lock", "YES")
        let unlock = app.buttons.containing(NSPredicate(format: "label BEGINSWITH 'Mở khoá'")).firstMatch
        XCTAssertTrue(unlock.appears(within: 20))
        sleep(3)
        shot("21-lock")
        // iOS asks for the passcode over the app. Its cross is not in the app's own tree; without the question the spot is empty.
        XCUIApplication(bundleIdentifier: "com.apple.springboard").coordinate(withNormalizedOffset: CGVector(dx: 0.095, dy: 0.106)).tap()
        sleep(2)
        app.buttons["Đăng xuất"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Đăng xuất khỏi iPhone này"].firstMatch.appears(within: 5))
        app.buttons["Đăng xuất khỏi iPhone này"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Xem nhà mẫu"].appears(within: 5))
    }

    @MainActor
    func testHidingASection() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Sắp xếp", app)
        let toggle = app.switches["Trợ lý nhà"]
        XCTAssertTrue(toggle.appears(within: 5))
        toggle.switches.firstMatch.tap()
        app.tabBars.buttons["Nhà"].tap()
        XCTAssertTrue(app.staticTexts["Vừa xảy ra"].appears(within: 10))
        XCTAssertFalse(app.buttons["Trợ lý nhà"].exists)
    }

    /// A real notification from this iPhone itself, tapped while the app is in the background.
    @MainActor
    func testNotificationOpensItsCamera() {
        let app = launch("-demo"), phone = XCUIApplication(bundleIdentifier: "com.apple.springboard")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Trên thiết bị này", app)
        let toggle = app.switches["Báo khi trong nhà có việc"]
        XCTAssertTrue(toggle.appears(within: 5))
        for attempt in 1 ... 3 where toggle.value as? String == "0" {
            if attempt == 3 { // iOS now and then never answers the app, and then only a new start asks again
                app.terminate()
                app.launch()
                app.tabBars.buttons["Cài đặt"].tap()
                setting("Trên thiết bị này", app)
                XCTAssertTrue(toggle.appears(within: 10))
            }
            toggle.switches.firstMatch.tap()
            sleep(1)
            // On a new, busy iPhone the notification service can take minutes to answer. The app locks the switch while it waits for iOS. Still free means that the tap was lost, in a page that was sliding in.
            let question = phone.alerts.firstMatch
            if question.appears(within: toggle.isEnabled ? 5 : 180) { question.buttons.element(boundBy: question.buttons.count - 1).tap() }
            // The answer takes a moment to come through, and a second tap would switch it off again.
            _ = XCTWaiter.wait(for: [XCTNSPredicateExpectation(predicate: NSPredicate(format: "value == '1'"), object: toggle)], timeout: 60)
            print("AUDIT notifications after tap \(attempt): \(toggle.value ?? "gone"), free \(toggle.isEnabled)")
        }
        let sample = app.buttons["Xem thử thông báo"]
        XCTAssertTrue(sample.appears(within: 10))
        shot("53-notifications")
        let words = NSPredicate(format: "label CONTAINS 'Thông báo thử'")
        let banner = phone.descendants(matching: .any).matching(words).firstMatch
        for attempt in 1 ... 3 { // the simulator now and then loses a notification, and then a new one has to be sent
            sample.tap()
            sleep(1) // iOS has to take it in before the app sleeps
            XCUIDevice.shared.press(.home)
            if banner.appears(within: 20) { break }
            // A slow Mac can miss the short banner; the notification then waits in the list.
            phone.coordinate(withNormalizedOffset: CGVector(dx: 0.2, dy: 0)).press(forDuration: 0.1, thenDragTo: phone.coordinate(withNormalizedOffset: CGVector(dx: 0.2, dy: 0.8)))
            if banner.appears(within: 15) { break }
            print("AUDIT notification \(attempt) never came")
            guard attempt < 3 else { break }
            XCUIDevice.shared.press(.home) // closes the list
            app.activate()
            XCTAssertTrue(sample.appears(within: 20))
        }
        XCTAssertTrue(banner.exists)
        shot("54-notification")
        banner.tap()
        XCTAssertTrue(app.navigationBars["Cổng"].appears(within: 10))
        shot("55-notification-opened")
        app.buttons["Đóng"].firstMatch.tap()
        XCTAssertTrue(toggle.appears(within: 5))
        toggle.switches.firstMatch.tap()
        XCTAssertTrue(sample.waitForNonExistence(timeout: 5))
    }

    @MainActor
    func testFastStream() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment = ["NOW": clipMP4.replacingOccurrences(of: "\n", with: "")]
        app.launch()
        XCTAssertTrue(app.buttons["Dựng bản đồ"].appears(within: 10))
        shot("72-home-without-map")
        app.tabBars.buttons["Camera"].tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        let live = app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH 'Trực tiếp'")).firstMatch
        XCTAssertTrue(live.appears(within: 10))
        sleep(3)
        shot("73-fast-stream")
        app.buttons["Bật tiếng"].tap()
        XCTAssertTrue(live.appears(within: 10))
        app.buttons["Toàn màn hình"].tap()
        sleep(1)
        shot("74-fast-stream-full")
        app.buttons["Đóng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Tắt tiếng"].appears(within: 5))
    }

    /// A recording frame by frame: its clock follows the video, stops with it, and goes on after the ten seconds of the clip.
    @MainActor
    func testFastRecording() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment = ["NOW": clipMP4.replacingOccurrences(of: "\n", with: "")]
        app.launch()
        app.tabBars.buttons["Camera"].tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        app.buttons["Xem lại"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Bật tiếng"].appears(within: 10))
        let shown = app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH 'Xem lại, '")).firstMatch
        func clock() -> Int { shown.label.suffix(8).split(separator: ":").compactMap { Int($0) }.reduce(0) { $0 * 60 + $1 } }
        sleep(3)
        let first = clock(), asked = Date()
        shot("85-fast-recording")
        sleep(15)
        let passed = clock() - first, real = Int(Date().timeIntervalSince(asked))
        XCTAssertTrue((real - 6 ... real + 4).contains(passed), "\(passed) seconds on the clock in \(real)")
        app.buttons["Tạm dừng"].tap()
        sleep(1)
        let still = clock()
        sleep(4)
        XCTAssertEqual(clock(), still)
        app.buttons["Phát"].tap()
        sleep(5)
        XCTAssertGreaterThan(clock(), still)
    }

    /// Several homes: how they are doing, lights, rules, Hoạt động thường nhật and the device that links a home.
    @MainActor
    func testChildSafety() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment["CHILD"] = "1"
        app.launch()
        let strip = app.buttons["children"]
        XCTAssertTrue(strip.appears(within: 10))
        XCTAssertTrue(strip.label.contains("Bi đang ở Phòng khách"), strip.label)
        shot("120-child-home")
        app.buttons["Hành trình của bé"].tap()
        XCTAssertTrue(app.navigationBars["An toàn cho bé"].appears(within: 5))
        XCTAssertTrue(app.staticTexts["Hành trình hôm nay"].appears(within: 5))
        shot("121-child")
        let stranger = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "cạnh người chưa nhận ra"))
        for _ in 0 ..< 3 where !stranger.firstMatch.isHittable { app.swipeUp() }
        shot("122-child-path")
        stranger.firstMatch.tap()
        XCTAssertTrue(app.buttons["Đúng là Bi"].appears(within: 5))
        shot("123-child-sighting")
        app.swipeUp()
        app.buttons["Ba"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Hành trình hôm nay"].appears(within: 5))
        XCTAssertTrue(stranger.firstMatch.waitForNonExistence(timeout: 5)) // the app knows who it was

        app.tabBars.buttons["Cài đặt"].tap()
        setting("An toàn cho bé", app)
        XCTAssertTrue(app.staticTexts["Đang theo dõi"].appears(within: 5))
        shot("124-child-settings")
        app.buttons["Thêm bé"].tap()
        XCTAssertTrue(app.textFields["Bi"].appears(within: 5))
        app.textFields["Bi"].tap()
        app.textFields["Bi"].typeText("Na")
        app.textFields["3 tuổi, cao ngang bàn ăn, tóc ngắn"].tap()
        app.textFields["3 tuổi, cao ngang bàn ăn, tóc ngắn"].typeText("5 tuoi")
        shot("125-child-form")
        let start = app.buttons["Bắt đầu theo dõi"]
        for _ in 0 ..< 5 where !start.isHittable { app.swipeUp() }
        XCTAssertFalse(start.isEnabled) // not before a guardian agrees
        app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "Tôi là cha mẹ")).firstMatch.switches.firstMatch.tap()
        shot("126-child-agree")
        start.tap()
        XCTAssertTrue(app.staticTexts["Na"].appears(within: 5))
        shot("127-child-two")
    }

    @MainActor
    func testPrivacy() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        let eye = app.buttons["Che riêng tư Cổng"].firstMatch
        XCTAssertTrue(eye.appears(within: 10))
        app.swipeUp() // from under the tab bar
        eye.tap()
        XCTAssertTrue(app.staticTexts["Riêng tư"].firstMatch.appears(within: 5)) // the badge
        XCTAssertFalse(app.descendants(matching: .any)["Ảnh mới nhất từ Cổng"].exists)
        shot("140-covered")
        app.staticTexts["Cổng"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Đang che riêng tư"].appears(within: 5))
        XCTAssertFalse(app.buttons["Rewind"].exists)
        shot("141-covered-camera")
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Tự mở lại")).firstMatch.tap()
        app.buttons["Sau 1 giờ"].tap()
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "Tự mở lại ")).firstMatch.appears(within: 5)) // "lúc" is left out before midnight, when it is tomorrow
        shot("142-covered-hour")
        eye.tap()
        XCTAssertTrue(app.staticTexts["Đang che riêng tư"].waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.buttons["Rewind"].appears(within: 5))
        app.buttons["Xem lại"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Về trực tiếp"].appears(within: 10))
        shot("143-covered-replay")
    }

    @MainActor
    func testMakersAndMailbox() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Imou", app)
        row("Kết nối một lần", app).tap()
        let secret = app.secureTextFields["App Secret"]
        XCTAssertTrue(secret.appears(within: 5))
        XCTAssertFalse(app.buttons["Thử và kết nối"].isEnabled)
        shot("144-imou-form")
        app.textFields["App ID"].tap()
        app.textFields["App ID"].typeText("lc1a2b3c4d")
        secret.tap()
        secret.typeText("mau")
        app.buttons["Thử và kết nối"].tap()
        let unknown = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Chưa biết là camera nào")).firstMatch
        XCTAssertTrue(unknown.appears(within: 5))
        XCTAssertTrue(app.buttons["Thử và kết nối"].waitForNonExistence(timeout: 5)) // the slide back
        let gate = app.buttons["Cổng"].firstMatch, matched = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Là camera Cổng")).firstMatch
        for _ in 0 ..< 5 where !matched.exists { // iOS offers to save the secret, sooner or later, and that takes a tap
            for owner in [app, XCUIApplication(bundleIdentifier: "com.apple.springboard")] where owner.buttons["Not Now"].exists { owner.buttons["Not Now"].tap() }
            if !gate.exists, unknown.isHittable { unknown.tap() }
            if gate.appears(within: 4), gate.isHittable { gate.tap() }
            _ = matched.appears(within: 4)
        }
        XCTAssertTrue(matched.exists)
        shot("145-imou")
        for _ in 0 ..< 4 where app.buttons["Gỡ kết nối"].exists { // the offer may come only now
            for owner in [app, XCUIApplication(bundleIdentifier: "com.apple.springboard")] where owner.buttons["Not Now"].appears(within: 2) { owner.buttons["Not Now"].tap() }
            app.navigationBars.buttons.firstMatch.tap()
            _ = app.buttons["Gỡ kết nối"].waitForNonExistence(timeout: 5)
        }
        XCTAssertFalse(app.buttons["Gỡ kết nối"].exists)

        setting("Kênh cảnh báo", app)
        row("Hộp thư gửi", app).tap()
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Dịch vụ thư")).firstMatch.tap()
        app.buttons["Zoho Mail, cá nhân hoặc gói miễn phí"].tap()
        XCTAssertTrue(app.descendants(matching: .any)["Xem máy chủ trong Zoho"].firstMatch.appears(within: 5))
        shot("146-zoho")

        app.tabBars.buttons["Camera"].tap()
        app.staticTexts["Phòng khách"].firstMatch.tap()
        app.buttons["Nâng cao"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Quét lại"].appears(within: 5))
        let ask = app.buttons["Nhập mật khẩu TP-Link"]
        dig(ask, app)
        ask.tap()
        XCTAssertTrue(app.secureTextFields["Mật khẩu"].appears(within: 5))
        shot("147-tapo")
        app.secureTextFields["Mật khẩu"].tap()
        app.secureTextFields["Mật khẩu"].typeText("mau")
        app.buttons["Thử và lưu"].tap()
        XCTAssertTrue(app.switches["Nhận diện người"].firstMatch.appears(within: 10))
        shot("148-tapo-on")
    }

    @MainActor
    func testPlayAll() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.buttons["Phát tất cả"].appears(within: 10))
        app.buttons["Phát tất cả"].tap()
        XCTAssertTrue(app.buttons["Dừng tất cả"].appears(within: 5))
        for name in ["Cổng", "Sân trước", "Phòng khách"] { XCTAssertTrue(app.buttons[name].isHittable) } // all in view
        shot("155-play-all")
        app.buttons["Cổng"].tap()
        XCTAssertTrue(app.buttons["Xem lại"].appears(within: 5))
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(app.buttons["Dừng tất cả"].appears(within: 5)) // goes on
        app.buttons["Dừng tất cả"].tap()
        XCTAssertTrue(app.buttons["Phát tất cả"].appears(within: 5))
    }

    @MainActor
    func testPeople() {
        let app = launch("-demo")
        app.tabBars.buttons["Sự kiện"].tap()
        row("Nhận diện", app).tap()
        XCTAssertTrue(app.buttons["Đúng là Ba"].appears(within: 10))
        shot("150-people")
        app.buttons["Đặt tên"].firstMatch.tap()
        XCTAssertTrue(app.navigationBars["Đây là ai?"].appears(within: 5))
        shot("151-who")
        app.buttons["Ba"].firstMatch.tap()

        // A name lasts for the day, a face for longer: asked for at once, kept only after somebody agrees.
        let use = app.buttons["Nhớ từ ảnh này"]
        XCTAssertTrue(use.appears(within: 5))
        XCTAssertFalse(use.isEnabled)
        app.switches.matching(NSPredicate(format: "label CONTAINS %@", "là người lớn và đã đồng ý")).firstMatch.switches.firstMatch.tap()
        shot("152-household-face")
        use.tap()
        XCTAssertTrue(app.buttons["Đúng, là người khác"].appears(within: 5)) // looks like somebody else: asked first
        shot("159-alike")
        app.buttons["Đúng, là người khác"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "Đã có 1 ảnh")).firstMatch.appears(within: 5))
        app.buttons["Đóng"].firstMatch.tap()
        XCTAssertTrue(said("Đoán đúng", app).appears(within: 5))
        shot("153-known")

        // An admin's own name: no alerts about them, unless a flow wants to run.
        let options = app.buttons.matching(identifier: "Tuỳ chọn cho Ba") // of the visit just named, then of the name
        for _ in 0 ..< 6 where !app.staticTexts["Đã nhớ khuôn mặt"].isHittable { app.swipeUp() }
        XCTAssertTrue(app.staticTexts["Đã nhớ khuôn mặt"].appears(within: 5))
        options.element(boundBy: options.count - 1).tap()
        app.buttons["Đây là tôi"].tap()
        XCTAssertTrue(app.buttons["Đánh dấu là Tôi"].appears(within: 5))
        shot("156-me")
        app.buttons["Đánh dấu là Tôi"].tap()
        XCTAssertTrue(app.staticTexts["Tôi"].firstMatch.appears(within: 5))
        shot("157-marked")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Tự động hoá", app)
        app.buttons["Tạo luồng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Chọn khối Khi"].appears(within: 5))
        app.buttons["Chọn khối Khi"].tap()
        app.buttons["Camera thấy"].firstMatch.tap()
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Khi chỉ có Tôi")).firstMatch.appears(within: 5))
        shot("158-flow-me")
    }

    @MainActor
    func testAutomations() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Tự động hoá", app)
        XCTAssertTrue(app.staticTexts["Bật đèn sân khi có người buổi tối"].appears(within: 5))
        XCTAssertTrue(said("vẫn chạy khi mất mạng", app).exists)
        shot("130-automations")
        app.buttons["Tuỳ chọn cho Bật đèn sân khi có người buổi tối"].tap()
        app.buttons["Lịch sử"].tap()
        XCTAssertTrue(said("Gửi bù sau khi mất mạng", app).appears(within: 5))
        app.buttons["Đóng"].firstMatch.tap()

        // The child came home and wasn't recognised: what the camera saw, and who of them it was.
        app.buttons["Tuỳ chọn cho Bé đi học về"].tap()
        app.buttons["Lịch sử"].tap()
        let day = row("Xem app đã thấy gì", app)
        XCTAssertTrue(day.appears(within: 5))
        shot("164-arrival-past")
        day.tap()
        XCTAssertTrue(said("không nhận ra bé", app).appears(within: 5))
        shot("165-arrival-day")
        app.buttons["Đây là Bi"].firstMatch.tap()
        XCTAssertTrue(said("có nhận ra bé", app).appears(within: 5))
        shot("166-arrival-named")
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Đóng"].firstMatch.tap()

        // One in words, looked over, tried and saved with a place on the first screen.
        let wish = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@ AND (elementType == %d OR elementType == %d)", "Mô tả luồng bằng lời", XCUIElement.ElementType.textField.rawValue, XCUIElement.ElementType.textView.rawValue)).firstMatch
        for _ in 0 ..< 3 where !wish.isHittable { app.swipeUp() }
        wish.tap()
        if app.buttons["Continue"].appears(within: 2) { app.buttons["Continue"].tap() } // iOS introducing its keyboard
        wish.typeText("Bat den khi co nguoi")
        // Small steps: a whole swipe can carry the button past the top, and the list then drops it.
        for _ in 0 ..< 8 where !app.buttons["Dựng luồng"].isHittable {
            let middle = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.4))
            middle.press(forDuration: 0.05, thenDragTo: middle.withOffset(CGVector(dx: 0, dy: -120)))
        }
        app.buttons["Dựng luồng"].tap()
        XCTAssertTrue(app.switches["Hiện ở trang Nhà"].appears(within: 5))
        flip("Hiện ở trang Nhà", app)
        shot("131-flow")
        row("Ở camera", app).tap()
        XCTAssertTrue(app.switches.matching(NSPredicate(format: "label CONTAINS %@", "Cần bật Nhận diện người")).firstMatch.appears(within: 5)) // the yard camera has it, switched off
        shot("132-flow-cameras")
        app.navigationBars.buttons.firstMatch.tap()
        let test = app.buttons["Chạy thử trên 7 ngày qua"]
        for _ in 0 ..< 6 where !test.isHittable { app.swipeUp() }
        shot("133-flow-then")
        test.tap()
        let ran = app.staticTexts["Luồng sẽ chạy 3 lần trong 7 ngày qua"]
        if !ran.appears(within: 5) { app.swipeUp() }
        XCTAssertTrue(ran.appears(within: 5))
        for _ in 0 ..< 4 where !app.buttons["Lưu và bật"].isHittable { app.swipeUp() }
        shot("134-flow-tried")
        app.buttons["Lưu và bật"].tap()
        XCTAssertTrue(app.buttons["Lưu và bật"].waitForNonExistence(timeout: 5))
        for _ in 0 ..< 4 { app.swipeDown() }
        XCTAssertTrue(app.staticTexts["Có người ngoài cổng ban đêm"].appears(within: 5))
        row("Camera làm được gì", app).tap()
        XCTAssertTrue(app.staticTexts["Phòng khách"].appears(within: 5))
        shot("135-abilities")
        app.navigationBars.buttons.firstMatch.tap()

        // The strip, and leaving the flow out for today.
        app.tabBars.buttons["Nhà"].tap()
        let strip = app.buttons["flows"]
        XCTAssertTrue(strip.appears(within: 10))
        shot("136-home-flows")
        strip.tap()
        app.buttons["Bỏ qua"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Bỏ qua hôm nay"].appears(within: 5))
        shot("137-skip")
        app.buttons["Bỏ qua hôm nay"].tap()
        XCTAssertTrue(said("Đang bỏ qua hết hôm nay", app).appears(within: 5))
        shot("138-skipped")

        // The counter.
        app.tabBars.buttons["Cài đặt"].tap()
        row("Màn hình quầy", app).tap()
        XCTAssertTrue(app.buttons["Xong: Chị Lan: cà phê sữa ít đường"].appears(within: 5))
        shot("139-counter")
        app.buttons["Xong: Chị Lan: cà phê sữa ít đường"].tap()
        XCTAssertTrue(app.staticTexts["Chưa có gì cần chuẩn bị"].appears(within: 5))
        app.buttons["Chị Lan đã tới"].tap()
        XCTAssertTrue(app.buttons["Xong: Chị Lan: cà phê sữa ít đường"].appears(within: 5))

        // Her face only after she agrees. The picture itself needs a real camera.
        app.buttons["Tuỳ chọn cho Chị Lan"].tap()
        app.buttons["Khuôn mặt"].tap()
        let shoot = app.buttons["Chụp khuôn mặt"]
        XCTAssertTrue(shoot.appears(within: 5))
        XCTAssertFalse(shoot.isEnabled)
        app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "Khách đồng ý cho quán")).firstMatch.switches.firstMatch.tap()
        XCTAssertTrue(shoot.isEnabled)
        shot("149-face")
    }

    /// A flow about a child without Child safety: who it is, then the face, right there.
    @MainActor
    func testChildFlow() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Tự động hoá", app)
        let use = app.buttons["Dùng mẫu Bé tới khu vực cần tránh"]
        for _ in 0 ..< 6 where !use.exists || !use.isHittable { app.swipeUp() }
        app.swipeUp() // out from under the tab bar
        shot("160-child-templates")
        use.tap()
        XCTAssertTrue(app.navigationBars["Bé nào?"].appears(within: 5))
        shot("161-which-child")
        app.buttons["Bi"].firstMatch.tap()
        let face = app.buttons["Nhớ khuôn mặt của Bi"]
        XCTAssertTrue(face.appears(within: 10))
        shot("162-child-flow")
        face.tap()
        XCTAssertTrue(app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "Bi là trẻ em")).firstMatch.appears(within: 5))
        XCTAssertFalse(app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "Bi là người lớn")).firstMatch.exists)
        shot("163-child-face")
    }

    /// The cameras in Quản trị: which need a look, the figures of one, and its page over time.
    @MainActor
    func testCameraHealth() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["homes"].appears(within: 10))
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Hub, ")).firstMatch.tap()
        XCTAssertTrue(said("Hay mất kết nối", app).appears(within: 5)) // the camera that the hub's sign is about
        sleep(1)
        shot("182-hub-camera")
        app.buttons["Đóng"].firstMatch.tap()
        let gate = row("Cổng, ", app)
        shot("77-monitor")
        gate.tap()
        XCTAssertTrue(said("Nước ngoài, 1", app).appears(within: 5))
        let more = app.buttons["Xem chi tiết"].firstMatch
        for _ in 0 ..< 3 where !more.isHittable || more.frame.maxY > app.tabBars.firstMatch.frame.minY { app.swipeUp() }
        shot("183-camera-figures")
        more.tap()
        XCTAssertTrue(app.buttons["Thông số khác"].appears(within: 5))
        shot("78-monitored-camera")
        app.buttons["Thông số khác"].tap()
        XCTAssertTrue(said("192.168.1.21", app).appears(within: 5))
        shot("188-camera-more")
        app.buttons["Mở camera"].tap()
        XCTAssertTrue(app.buttons["Rewind"].appears(within: 10))
        app.navigationBars.buttons.firstMatch.tap()
        for _ in 0 ..< 5 { app.swipeUp() }
        shot("79-destinations")
        XCTAssertTrue(said("Kết nối ra Internet do router báo", app).exists)
    }

    @MainActor
    func testSecondHub() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["homes"].appears(within: 10))
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        let change = row("Chuyển sang Hub phụ", app)
        XCTAssertTrue(said("Sẵn sàng thay", app).exists)
        shot("184-second-hub")
        change.tap()
        XCTAssertTrue(app.buttons["Chuyển"].appears(within: 5))
        shot("185-second-hub-asks")
        app.buttons["Chuyển"].tap()
        XCTAssertTrue(app.staticTexts["Đã chuyển sang Hub phụ"].appears(within: 10))
        shot("186-second-hub-leads")
        row("Gỡ Hub phụ", app).tap()
        XCTAssertTrue(app.buttons["Gỡ"].appears(within: 5))
        app.buttons["Gỡ"].tap()
        XCTAssertTrue(row("Thêm trên bản web", app).appears(within: 5))
        shot("187-no-second-hub")
    }

    /// Smart devices that connect to the server, and a flow that one of them starts.
    @MainActor
    func testDeviceGateway() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Thiết bị thông minh", app)
        let look = row("Tìm trong mạng", app)
        XCTAssertTrue(app.staticTexts["Đã thêm"].firstMatch.exists)
        shot("190-gateway")
        look.tap()
        let join = app.buttons["Nối Tasmota"]
        XCTAssertTrue(join.appears(within: 5))
        dig(join, app)
        join.tap()
        XCTAssertTrue(said("192.168.1.5", app).appears(within: 5))
        app.buttons["Chuyển"].firstMatch.tap()
        XCTAssertTrue(said("Đã cài.", app).appears(within: 5))
        shot("191-gateway-found")

        row("Nối thiết bị khác", app).tap()
        XCTAssertTrue(said("mqtt://192.168.1.10:1883", app).appears(within: 5))
        app.buttons["Tạo mật khẩu mới"].tap()
        XCTAssertTrue(app.buttons["Tạo"].appears(within: 5))
        app.buttons["Tạo"].tap()
        XCTAssertTrue(app.staticTexts["mau-mat-khau-moi"].appears(within: 5))
        shot("192-gateway-other")
        app.buttons["Đóng"].firstMatch.tap()

        let room = app.buttons["Thêm Phòng ngủ"]
        for _ in 0 ..< 4 where !room.isHittable { app.swipeDown() }
        room.tap()
        XCTAssertTrue(app.staticTexts["Dùng những gì"].appears(within: 5))
        shot("193-gateway-add")
        app.buttons["Thêm"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Thêm phần khác của Phòng ngủ"].appears(within: 10)) // the battery wasn't chosen
        app.navigationBars.buttons.firstMatch.tap()

        setting("Tự động hoá", app)
        row("Tạo luồng", app).tap()
        app.buttons["Chọn khối Khi"].firstMatch.tap()
        app.buttons["Cảm biến báo"].firstMatch.tap()
        XCTAssertTrue(said("Cảm biến nào", app).appears(within: 5))
        shot("194-sensor-flow")
        said("Loại cảm biến", app).tap()
        app.buttons["Cửa"].firstMatch.tap()
        XCTAssertTrue(said("mở ra", app).appears(within: 5))
        XCTAssertTrue(said("Cửa chính", app).exists)
        shot("195-door-flow")
        app.buttons["Bỏ Cảm biến báo"].tap()
        app.buttons["Chọn khối Khi"].firstMatch.tap()
        app.buttons["Nắng mưa"].firstMatch.tap()
        XCTAssertTrue(said("Mưa lúc không phơi đồ", app).appears(within: 5))
        XCTAssertTrue(said("Dây phơi", app).exists)
        shot("200-weather-flow")
        app.buttons["Huỷ"].firstMatch.tap()
        if app.buttons["Bỏ thay đổi"].appears(within: 2) { app.buttons["Bỏ thay đổi"].tap() }

        // An open door is a word, not a limit that was passed.
        app.tabBars.buttons["Nhà"].tap()
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        for _ in 0 ..< 8 where !said("Đang mở", app).exists { app.swipeUp() }
        XCTAssertTrue(said("Đang mở", app).exists)
        shot("196-door-sensor")
    }

    /// A Matter bridge by its code, and a meter that speaks Modbus.
    @MainActor
    func testMatterAndModbus() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Thiết bị thông minh", app)
        row("Ghép thiết bị Matter", app).tap()
        let code = app.textFields["Mã ghép nối"]
        XCTAssertTrue(code.appears(within: 5))
        code.tap()
        code.typeText("1234-567-8901")
        shot("201-matter-code")
        app.buttons["Ghép"].tap()
        let remove = app.buttons["Gỡ Hue Bridge"]
        XCTAssertTrue(code.waitForNonExistence(timeout: 10))
        dig(remove, app)
        XCTAssertTrue(said("Cầu nối của 1 thiết bị", app).exists)
        shot("202-matter-paired")
        remove.tap()
        XCTAssertTrue(app.buttons["Gỡ"].appears(within: 5))
        app.buttons["Gỡ"].tap()
        XCTAssertTrue(app.buttons["Vẫn gỡ"].appears(within: 5)) // it doesn't answer
        shot("203-matter-away")
        app.buttons["Vẫn gỡ"].tap()
        XCTAssertTrue(remove.waitForNonExistence(timeout: 10))

        app.tabBars.buttons["Nhà"].tap()
        app.buttons["homes"].tap()
        row("Quản trị", app).tap()
        row("Thêm cảm biến", app).tap()
        XCTAssertTrue(said("Thấy 3 thiết bị", app).appears(within: 5))
        said("Một số đo qua Modbus", app).tap()
        XCTAssertTrue(said("192.168.1.61, Modbus", app).appears(within: 5)) // chosen by itself
        row("Đọc thử", app).tap()
        XCTAssertTrue(said("Công suất: 735 W", app).appears(within: 5))
        shot("204-modbus-meter")
        row("Thiết bị loại khác", app).tap()
        let register = app.textFields.matching(NSPredicate(format: "placeholderValue == %@", "40101")).firstMatch
        dig(register, app)
        register.tap()
        register.typeText("40101")
        for _ in 0 ..< 4 where !app.buttons["Đọc thử"].isHittable { app.swipeDown() }
        app.buttons["Đọc thử"].tap()
        XCTAssertTrue(said("16 bit: 2.301", app).appears(within: 5))
        said("Chia cho", app).tap()
        app.buttons["10"].firstMatch.tap()
        XCTAssertTrue(said("16 bit: 230,1", app).appears(within: 5))
        shot("205-modbus-register")
    }

    /// An AI chip that stopped, and is tried again.
    @MainActor
    func testChip() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment["CHIP"] = "1"
        app.launch()
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Chip AI", app)
        XCTAssertTrue(app.staticTexts["Không chạy"].appears(within: 5))
        shot("206-chip-failed")
        app.buttons["Thử lại"].tap()
        XCTAssertTrue(app.staticTexts["Đang chạy"].appears(within: 15)) // by itself, after it started
        XCTAssertFalse(app.buttons["Thử lại"].exists)
        shot("207-chip-works")
        app.buttons["Dịch vụ AI"].tap()
        let remove = app.buttons["Xoá key đã lưu"]
        dig(remove, app)
        remove.tap()
        XCTAssertTrue(app.staticTexts["AI sẽ tắt, trừ khi máy chủ có key riêng trong cấu hình."].appears(within: 5))
        shot("208-question")
    }

    /// A photo of a label with this code.
    @MainActor
    private func label(_ text: String) -> String {
        let code = CIFilter.qrCodeGenerator()
        code.message = Data(text.utf8)
        let picture = code.outputImage!.transformed(by: CGAffineTransform(scaleX: 8, y: 8)), side = picture.extent.width
        let drawn = UIImage(cgImage: CIContext().createCGImage(picture, from: picture.extent)!)
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        return UIGraphicsImageRenderer(size: CGSize(width: side + 200, height: side + 200), format: format).pngData { page in
            UIColor.white.setFill()
            page.fill(CGRect(x: 0, y: 0, width: side + 200, height: side + 200))
            drawn.draw(at: CGPoint(x: 100, y: 100))
        }.base64EncodedString()
    }

    /// Cameras by their labels, from photos: one signs in by itself, one gets its first password, one wants another. Then one without a password, found by the search.
    @MainActor
    func testLabels() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment["LABELS"] = [1, 2, 3].map { label("{SN:DEMO000\($0),DT:IPC-C22EP-A-imou,SC:L2000000,NC:005}") }.joined(separator: ",") + "," + label("https://example.com")
        app.launch()
        app.tabBars.buttons["Camera"].tap()
        app.buttons["Thêm camera"].firstMatch.tap()
        row("Quét tem camera", app).tap()
        XCTAssertTrue(app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "Mã này không phải mã trên tem")).firstMatch.appears(within: 30))
        shot("209-labels")
        let password = app.secureTextFields["Mật khẩu"], add = app.collectionViews.buttons["Thêm camera"].firstMatch // not the question mark, which has the same name
        dig(password, app)
        XCTAssertFalse(add.isEnabled)
        password.tap()
        password.typeText("matkhau123")
        dig(add, app) // from under the keyboard
        add.tap()
        XCTAssertTrue(password.waitForNonExistence(timeout: 10))
        let first = app.buttons["Đặt mật khẩu và thêm"]
        dig(first, app)
        first.tap()
        XCTAssertTrue(first.waitForNonExistence(timeout: 10))
        shot("210-labels-added")

        row("Cách khác", app).tap()
        row("Tự tìm trong mạng", app).tap()
        row("IPC-C22EP", app).tap()
        shot("211-new-camera")
        let new = app.textFields["Mật khẩu mới"]
        dig(new, app)
        app.buttons["Thêm 3 camera"].tap()
        XCTAssertTrue(app.alerts["Chưa làm được"].appears(within: 5))
        shot("212-new-password")
    }

    /// The Zigbee stick in the server: use it, let a device in, remove it, stop.
    @MainActor
    func testZigbeeStick() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Thiết bị thông minh", app)
        let use = app.buttons["Dùng Sonoff Zigbee 3.0 USB Dongle Plus"]
        XCTAssertTrue(use.appears(within: 5))
        dig(use, app)
        shot("197-zigbee-found")
        use.tap()
        let pair = app.buttons["Ghép thiết bị"]
        XCTAssertTrue(pair.appears(within: 5))
        XCTAssertTrue(said("Zigbee đang chạy", app).exists)
        pair.tap()
        XCTAssertTrue(said("Giữ nút ghép", app).appears(within: 5))
        shot("198-zigbee-pairing")
        app.buttons["Xong"].firstMatch.tap()
        XCTAssertTrue(pair.appears(within: 5))
        let remove = app.buttons["Gỡ Cảm biến cửa"]
        dig(remove, app)
        shot("199-zigbee-paired")
        remove.tap()
        XCTAssertTrue(app.buttons["Gỡ"].appears(within: 5))
        app.buttons["Gỡ"].tap()
        XCTAssertTrue(remove.waitForNonExistence(timeout: 10))
        let stop = app.buttons["Ngừng dùng USB Zigbee"]
        for _ in 0 ..< 4 where !stop.isHittable { app.swipeDown() }
        stop.tap()
        XCTAssertTrue(app.buttons["Ngừng dùng"].appears(within: 5))
        app.buttons["Ngừng dùng"].tap()
        XCTAssertTrue(use.appears(within: 5))
    }

    /// The app's own Zigbee driver: one kind of chip, a warning with "try again", and an alarm added as a siren.
    @MainActor
    func testZigbeeOwn() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment["OWN"] = "1"
        app.launch()
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Thiết bị thông minh", app)
        let use = app.buttons["Dùng USB Serial"]
        XCTAssertTrue(use.appears(within: 5))
        let untried = said("mới chỉ thử với thiết bị giả lập", app)
        dig(untried, app)
        XCTAssertTrue(untried.exists)
        XCTAssertTrue(said("Chưa dùng được loại USB này", app).exists)
        XCTAssertFalse(app.buttons["Dùng TI CC2652 USB"].exists)
        shot("213-zigbee-own-found")
        use.tap()
        XCTAssertFalse(app.buttons["Texas Instruments (CC2652, CC1352)"].appears(within: 2))
        let again = app.buttons["Thử lại"], pair = app.buttons["Ghép thiết bị"]
        let warning = said("chưa chịu gửi số liệu", app)
        dig(warning, app)
        XCTAssertTrue(warning.exists)
        XCTAssertTrue(again.exists && pair.exists)
        shot("214-zigbee-own-warning")
        again.tap()
        XCTAssertTrue(again.waitForNonExistence(timeout: 10))
        XCTAssertFalse(warning.exists)
        dig(pair, app)
        pair.tap()
        let holding = said("Giữ nút ghép", app), done = app.buttons["Xong"].firstMatch
        dig(holding, app)
        XCTAssertTrue(holding.appears(within: 5))
        dig(done, app)
        done.tap()
        let add = app.buttons["Thêm Còi báo động"]
        dig(add, app)
        add.tap()
        XCTAssertTrue(said("Còi, tự tắt", app).appears(within: 5))
        shot("215-zigbee-own-alarm")
        let save = app.buttons["Thêm"] // exactly: the rows behind the sheet are "Thêm <name>"
        save.tap()
        XCTAssertTrue(save.waitForNonExistence(timeout: 10))
        let siren = app.staticTexts.matching(NSPredicate(format: "label BEGINSWITH %@", "Còi, ")).firstMatch // the gadget's row
        for _ in 0 ..< 6 where !siren.isHittable { app.swipeDown() }
        XCTAssertTrue(siren.exists)
    }

    @MainActor
    func testDimAndCurtain() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment["DIM"] = "1"
        app.launch()
        let strip = app.buttons["homes"]
        XCTAssertTrue(strip.appears(within: 10))
        strip.tap()

        let light = app.sliders["Độ sáng Đèn phòng khách"]
        dig(light, app)
        light.adjust(toNormalizedSliderPosition: 0.8)
        XCTAssertTrue(app.buttons["Tắt Đèn phòng khách"].appears(within: 5))
        XCTAssertGreaterThan(Int((light.value as? String ?? "").dropLast()) ?? 0, 65) // it was 60
        shot("217-dim")

        let close = app.buttons["Đóng Rèm khách"], opening = app.sliders["Độ mở Rèm khách"]
        dig(opening, app)
        XCTAssertTrue(app.buttons["Mở Rèm khách"].exists && app.buttons["Dừng Rèm khách"].exists)
        XCTAssertTrue(said("Đang để mở 40%", app).exists)
        close.tap()
        XCTAssertTrue(said("Đã đóng", app).appears(within: 5))
        app.buttons["Dừng Rèm khách"].tap()
        XCTAssertTrue(said("Đang để mở 50%", app).appears(within: 5)) // where the demo's motor stops
        let thumb = opening.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        thumb.press(forDuration: 0.05, thenDragTo: thumb.withOffset(CGVector(dx: 0, dy: 120))) // a scroll that starts on the slider
        XCTAssertFalse(said("Đang gửi", app).appears(within: 2))
        XCTAssertTrue(said("Đang để mở 50%", app).exists)
        dig(opening, app)
        app.buttons["Mở Rèm khách"].tap()
        XCTAssertTrue(said("Đã mở hết", app).appears(within: 5))
        opening.adjust(toNormalizedSliderPosition: 0.3)
        XCTAssertTrue(said("Đang để mở", app).appears(within: 5))
        shot("218-curtain")

        // A motor that doesn't say what it moves is added only once somebody says it is a curtain.
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Thiết bị thông minh", app)
        let add = app.buttons["Thêm Rèm phòng ngủ"]
        dig(add, app)
        add.tap()
        let save = app.buttons["Thêm"] // exactly: the rows behind the sheet are "Thêm <name>"
        let part = app.switches.matching(NSPredicate(format: "label BEGINSWITH %@", "Rèm")).firstMatch
        XCTAssertTrue(part.appears(within: 5))
        XCTAssertFalse(save.isEnabled)
        part.switches.firstMatch.tap()
        XCTAssertTrue(app.switches["Đây là rèm, không phải cửa hay cổng"].appears(within: 5))
        XCTAssertFalse(save.isEnabled)
        flip("Đây là rèm, không phải cửa hay cổng", app)
        XCTAssertTrue(save.isEnabled)
        shot("219-curtain-sure")
        save.tap()
        XCTAssertTrue(save.waitForNonExistence(timeout: 10))

        app.navigationBars.buttons.firstMatch.tap()
        setting("Tự động hoá", app)
        app.buttons["Tuỳ chọn cho Bật đèn sân khi có người buổi tối"].tap()
        app.buttons["Sửa"].tap()
        let device = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@ AND (label CONTAINS %@ OR value CONTAINS %@)", "Thiết bị", "Đèn sân", "Đèn sân")).firstMatch
        dig(device, app)
        device.tap()
        app.buttons["Rèm khách"].firstMatch.tap()
        let what = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Làm gì")).firstMatch
        dig(what, app)
        what.tap()
        app.buttons["Đóng"].firstMatch.tap()
        let save2 = app.buttons["Lưu"]
        dig(save2, app)
        save2.tap()
        XCTAssertTrue(save2.waitForNonExistence(timeout: 5))
        XCTAssertTrue(said("đóng Rèm khách", app).appears(within: 5))
        shot("220-curtain-flow")
    }

    @MainActor
    func testHomes() {
        let app = launch("-demo")
        let strip = app.buttons["homes"]
        XCTAssertTrue(strip.appears(within: 10))
        shot("100-home-strip")
        strip.tap()
        XCTAssertTrue(app.buttons["Bật Đèn sân"].appears(within: 5))
        shot("101-homes")
        app.buttons["Bật Đèn sân"].tap()
        XCTAssertTrue(app.buttons["Tắt Đèn sân"].appears(within: 5))

        // Quản trị: the map, one machine with its charts, an update, and a sensor chosen from what was found.
        row("Quản trị", app).tap()
        let shop = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Xưởng, ")).firstMatch
        XCTAssertTrue(shop.appears(within: 5))
        shot("103-manage")
        app.buttons["Mất kết nối: 1"].tap()
        shot("177-star-lit")
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Hub, ")).firstMatch.tap()
        XCTAssertTrue(said("Đang nối, 1/2", app).appears(within: 5))
        XCTAssertFalse(shop.isHittable)
        sleep(1) // the figures come one after the other
        shot("178-star-hub")
        app.buttons["Đóng"].firstMatch.tap()
        shop.tap()
        XCTAssertTrue(said("Trả lời, 38 ms", app).appears(within: 5))
        sleep(1)
        shot("179-star-place")
        row("Xem chi tiết", app).tap()
        XCTAssertTrue(app.staticTexts["Bộ xử lý"].firstMatch.appears(within: 5))
        shot("170-node")
        row("Cập nhật ngay", app).tap()
        let agree = app.buttons.matching(NSPredicate(format: "label == 'Cập nhật'")).firstMatch
        XCTAssertTrue(agree.appears(within: 5))
        agree.tap()
        XCTAssertTrue(app.buttons["Cập nhật ngay"].waitForNonExistence(timeout: 5))
        let system = row("Cập nhật hệ điều hành", app)
        system.tap()
        XCTAssertTrue(said("tự quay lại bản cũ", app).appears(within: 5))
        shot("175-system")
        agree.tap()
        XCTAssertTrue(system.waitForNonExistence(timeout: 5))
        XCTAssertTrue(said("Chưa tự làm gì", app).exists)
        let again = app.buttons["Thử lại"]
        dig(again, app)
        XCTAssertTrue(said("Máy này quá chậm", app).exists)
        again.tap()
        XCTAssertTrue(said("0,9 giây mỗi ảnh", app).appears(within: 5))
        XCTAssertTrue(again.waitForNonExistence(timeout: 5))
        shot("216-finder")
        for _ in 0 ..< 6 where !app.staticTexts["Thời gian trả lời"].exists { app.swipeUp() }
        shot("171-node-charts")
        for _ in 0 ..< 6 { app.swipeUp() }
        shot("172-node-sensor")
        app.navigationBars.buttons.firstMatch.tap()
        row("Thêm cảm biến", app).tap()
        XCTAssertTrue(said("Thấy 3 thiết bị", app).appears(within: 5))
        said("Một số đo, như nhiệt độ", app).tap()
        row("Đọc thử", app).tap()
        let called = app.textFields.matching(NSPredicate(format: "placeholderValue == %@", "Kho lạnh")).firstMatch
        XCTAssertTrue(said("Theo dõi số nào", app).appears(within: 5))
        for _ in 0 ..< 4 where !called.exists || !called.isHittable { app.swipeUp() }
        called.tap()
        called.typeText("Tu lanh")
        shot("173-sensor")
        row("Lưu", app).tap()
        XCTAssertTrue(app.buttons["Lưu"].waitForNonExistence(timeout: 5))
        for _ in 0 ..< 4 where !app.staticTexts["Tu lanh"].exists { app.swipeUp() }
        XCTAssertTrue(said("Tu lanh", app).appears(within: 5))
        for _ in 0 ..< 4 { app.swipeUp() }
        shot("174-manage-end")
        for _ in 0 ..< 6 { app.swipeDown() }
        app.buttons["Thêm nhà"].firstMatch.tap()
        app.alerts.textFields.firstMatch.tap()
        app.alerts.textFields.firstMatch.typeText("Ba me")
        app.alerts.buttons["Tiếp tục"].tap()
        XCTAssertTrue(app.buttons["Gửi liên kết sang máy tính"].appears(within: 5))
        shot("104-install")
        app.buttons["Đóng"].firstMatch.tap()
        let new = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", "Ba me, ")).firstMatch
        XCTAssertTrue(new.appears(within: 5))
        if app.buttons["Đóng"].firstMatch.appears(within: 1) { app.buttons["Đóng"].firstMatch.tap() } // the place that was open on the map
        new.tap()
        XCTAssertTrue(app.buttons["Cài thiết bị"].appears(within: 5))
        app.buttons["Đóng"].firstMatch.tap()
        sleep(1)
        shot("180-star-three")

        app.tabBars.buttons["Cài đặt"].tap()
        XCTAssertTrue(app.navigationBars["Cài đặt"].appears(within: 5))
        shot("102-settings")
        setting("Quy tắc", app)
        row("Nhà nghỉ Đà Lạt", app).tap()
        XCTAssertTrue(app.switches["Báo cho gia đình"].appears(within: 5))
        shot("105-rules")
        app.swipeUp()
        XCTAssertTrue(said("đổi mật khẩu các camera", app).appears(within: 5))
        shot("176-alone")
        app.buttons["Lưu quy tắc"].tap()
        XCTAssertTrue(said("Quy tắc riêng", app).appears(within: 5))
        app.navigationBars.buttons.firstMatch.tap()

        setting("Thiết bị thông minh", app)
        row("Tìm trên camera", app).tap()
        let add = app.buttons["Thêm 2 của Cổng"]
        XCTAssertTrue(add.appears(within: 5))
        add.tap()
        XCTAssertTrue(app.textFields["Đèn sân"].appears(within: 5))
        app.textFields["Đèn sân"].tap()
        app.textFields["Đèn sân"].typeText("Coi")
        shot("106-gadget")
        app.buttons["Lưu"].tap()
        XCTAssertTrue(app.staticTexts["Coi"].appears(within: 5))
        shot("107-gadgets")
        app.navigationBars.buttons.firstMatch.tap()

        setting("Hoạt động thường nhật", app)
        app.buttons["Bật hoạt động thường nhật"].tap()
        XCTAssertTrue(app.buttons["Tôi đồng ý bật"].appears(within: 5))
        XCTAssertFalse(app.buttons["Tôi đồng ý bật"].isEnabled) // not before a camera is chosen
        flip("Phòng khách", app)
        flip("Bà", app)
        shot("108-rhythm-form")
        app.buttons["Tôi đồng ý bật"].tap()
        XCTAssertTrue(app.staticTexts["Đang bật"].appears(within: 5))
        shot("109-rhythm")
        app.navigationBars.buttons.firstMatch.tap()

        setting("Lời nhắc", app)
        app.buttons["Tuỳ chọn cho Trước cổng"].tap()
        app.buttons["Sửa"].tap()
        app.swipeUp()
        XCTAssertTrue(app.staticTexts["Bật thêm"].appears(within: 5))
        shot("110-reminder-switch")
    }

    /// What an admin does with the server itself, and cameras that need Xiaomi's account.
    @MainActor
    func testServerPages() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        setting("Cập nhật", app)
        XCTAssertTrue(app.buttons["Cập nhật"].appears(within: 5))
        XCTAssertTrue(said("1.17.0", app).exists)
        shot("90-update")
        let updates = app.buttons.matching(NSPredicate(format: "label == 'Cập nhật'"))
        let before = updates.allElementsBoundByIndex.map(\.frame) // the page's name above and the wide button
        updates.allElementsBoundByIndex.max { $0.frame.width < $1.frame.width }?.tap()
        XCTAssertTrue(said("Cập nhật lên phiên bản 1.17.0?", app).appears(within: 5))
        shot("90-question")
        let agree = updates.allElementsBoundByIndex.first { !before.contains($0.frame) }
        XCTAssertNotNil(agree)
        agree?.tap()
        XCTAssertTrue(said("Đang tải bản mới", app).appears(within: 15))
        shot("90-updating")
        XCTAssertTrue(said("Đã cập nhật lên phiên bản 1.17.0", app).appears(within: 30))
        shot("90-updated")
        app.navigationBars.buttons.firstMatch.tap()

        setting("Sao lưu", app)
        XCTAssertTrue(app.buttons["Sao lưu ngay"].appears(within: 5))
        shot("91-backup")
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Khôi phục bản'")).firstMatch.tap()
        XCTAssertTrue(app.buttons["Khôi phục"].appears(within: 5))
        XCTAssertFalse(app.buttons["Khôi phục"].isEnabled) // not before the tick and the code
        shot("92-restore")
        app.buttons["Huỷ"].firstMatch.tap()
        app.buttons["Đổi lịch và số bản giữ lại"].tap()
        XCTAssertTrue(app.switches["Tự sao lưu"].appears(within: 5))
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Giữ lại bao nhiêu bản'")).firstMatch.tap()
        app.buttons["3 bản gần nhất"].firstMatch.tap()
        shot("99-backup-plan")
        app.buttons["Lưu"].firstMatch.tap()
        app.buttons["Xoá và lưu"].firstMatch.tap() // two old ones go
        XCTAssertTrue(app.buttons["Bản sao lưu trên cloud"].appears(within: 5))
        app.buttons["Bản sao lưu trên cloud"].tap()
        row("Kết nối OneDrive", app).tap()
        XCTAssertTrue(app.buttons["Sao chép địa chỉ"].appears(within: 5))
        shot("114-cloud-onedrive")
        app.navigationBars.buttons.firstMatch.tap()
        row("Kết nối Google Drive", app).tap()
        XCTAssertTrue(app.buttons["Mở Google Drive để cho phép"].appears(within: 5))
        shot("115-cloud-google")
        app.buttons["Mở Google Drive để cho phép"].tap()
        XCTAssertTrue(app.buttons["Khôi phục từ Google Drive"].appears(within: 5))
        shot("116-clouds")
        app.buttons["Khôi phục từ Google Drive"].tap()
        app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Khôi phục bản'")).firstMatch.tap()
        XCTAssertTrue(app.secureTextFields["Mật khẩu của bản sao"].appears(within: 5))
        shot("117-cloud-restore")
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(app.buttons["Tải bản sao lưu về máy"].appears(within: 5))
        app.buttons["Tải bản sao lưu về máy"].tap()
        XCTAssertTrue(app.buttons["Tải bản sao lưu"].appears(within: 5))
        shot("93-backup-file")
        app.navigationBars.buttons.firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()

        setting("Đăng nhập", app)
        row("Microsoft", app).tap()
        XCTAssertTrue(app.buttons["Sao chép địa chỉ"].appears(within: 5))
        shot("94-signin")
        app.navigationBars.buttons.firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()

        setting("Nhật ký lỗi", app)
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'camera Sân trước'")).firstMatch.appears(within: 5)) // the name, not the id
        app.buttons["Sao chép để gửi đi"].tap()
        XCTAssertTrue(app.buttons["Đã sao chép"].appears(within: 3))
        shot("95-problems")

        app.tabBars.buttons["Camera"].tap()
        app.buttons["Thêm camera"].firstMatch.tap()
        row("Thêm camera Xiaomi, IMILAB", app).tap()
        let name = app.textFields["Số điện thoại, email hoặc mã tài khoản"]
        XCTAssertTrue(name.appears(within: 5))
        shot("96-xiaomi")
        name.tap()
        name.typeText("nha")
        app.secureTextFields["Mật khẩu"].tap()
        app.secureTextFields["Mật khẩu"].typeText("matkhau")
        app.buttons["Đăng nhập Xiaomi"].tap()
        let code = app.textFields["Mã xác nhận"]
        XCTAssertTrue(code.appears(within: 5))
        code.tap()
        code.typeText("123456")
        app.buttons["Tiếp tục"].tap()
        XCTAssertTrue(app.buttons["Thêm Bếp"].appears(within: 5))
        app.buttons["Thêm Bếp"].tap()
        XCTAssertTrue(app.staticTexts["Đã thêm"].appears(within: 5))
        shot("97-xiaomi-cameras")
    }

    @MainActor
    func testScanOnTheMap() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(vi)", "-AppleLocale", "vi_VN"]
        app.launchEnvironment = ["SCAN": roomGLB]
        app.launch()
        XCTAssertTrue(app.buttons["Sửa bản đồ"].appears(within: 20))
        sleep(4)
        XCTAssertFalse(app.staticTexts["Chưa tải được mô hình nhà."].exists)
        shot("56-scan-home")
        app.buttons["Sửa bản đồ"].tap()
        app.buttons["Mô hình 3D"].firstMatch.tap()
        XCTAssertTrue(app.sliders.firstMatch.appears(within: 5))
        sleep(3)
        shot("57-scan-editor")
    }

    @MainActor
    func testEnglish() {
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.buttons["Home assistant"].appears(within: 20))
        sleep(3)
        shot("60-home-en")
        for (n, tab) in ["Cameras", "Events", "Help", "Settings"].enumerated() {
            app.tabBars.buttons[tab].tap()
            XCTAssertTrue(app.navigationBars[tab].appears(within: 5))
            shot("6\(n + 1)-\(tab.lowercased())-en")
        }
    }

    /// Lists what Apple's own accessibility audit finds on each tab.
    @MainActor
    func testAccessibilityAudit() throws {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Trợ lý nhà"].appears(within: 20))
        for tab in ["Nhà", "Camera", "Sự kiện", "Trợ giúp", "Cài đặt"] {
            app.tabBars.buttons[tab].tap()
            sleep(2)
            // One kind at a time: all at once take longer on a slow Mac than Apple allows.
            for kind: XCUIAccessibilityAuditType in [.contrast, .elementDetection, .hitRegion, .sufficientElementDescription, .dynamicType, .textClipped, .trait] {
                let start = Date()
                let audit = {
                    try app.performAccessibilityAudit(for: kind) { issue in
                        print("AUDIT \(tab): \(issue.compactDescription) | \(issue.element?.label ?? "-")")
                        return true
                    }
                }
                // -56 is Apple's audit running out of its own time, which says nothing about the app.
                do { try audit() } catch let error as NSError where error.code == -56 { try audit() }
                print("AUDIT \(tab): kind \(kind.rawValue) took \(Int(Date().timeIntervalSince(start))) s")
            }
        }
    }
}
