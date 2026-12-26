import XCTest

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
        XCTAssertTrue(app.alerts["Chưa làm được"].waitForExistence(timeout: 5))
    }

    @MainActor
    private func map(_ n: Int) {
        let app = launch("-demo", "-maptest", "\(n)")
        app.buttons["Mở bản đồ lớn để xoay"].firstMatch.tap()
        sleep(6)
        shot("9\(n)-map")
    }

    @MainActor func testMap0() { map(0) }
    @MainActor func testMap1() { map(1) }
    @MainActor func testMap2() { map(2) }
    @MainActor func testMap3() { map(3) }
    @MainActor func testMap4() { map(4) }
    @MainActor func testMap5() { map(5) }
    @MainActor func testMap6() { map(6) }

    @MainActor
    func testMapEditorAlone() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Sửa bản đồ"].waitForExistence(timeout: 20))
        app.buttons["Sửa bản đồ"].tap()
        XCTAssertTrue(app.navigationBars["Sửa bản đồ"].waitForExistence(timeout: 5))
        sleep(6)
        shot("30-editor-first")
        app.sliders.firstMatch.adjust(toNormalizedSliderPosition: 0.2)
        sleep(3)
        shot("31-editor-moved")
    }

    @MainActor
    func testEveryScreen() {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Trợ lý Nhà"].waitForExistence(timeout: 20))
        sleep(3) // the 3D view draws its first frames
        shot("02-home")
        app.buttons["Để tôi lo"].tap()
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'Bạn đang lo việc này'")).firstMatch.waitForExistence(timeout: 5))
        shot("16-home-taken")
        app.buttons["Mở bản đồ lớn để xoay"].tap()
        XCTAssertTrue(app.navigationBars["Bản đồ nhà"].waitForExistence(timeout: 5))
        sleep(6)
        shot("19-map-large")
        sleep(6)
        shot("37-map-large-later")
        app.buttons["Xong"].firstMatch.tap()

        app.swipeUp()
        sleep(1)
        shot("15-home-lower")
        app.swipeDown()
        app.buttons["Trợ lý Nhà"].tap()
        XCTAssertTrue(app.navigationBars["Trợ lý Nhà"].waitForExistence(timeout: 5))
        shot("03-assistant")
        app.buttons["Xong"].firstMatch.tap()

        app.buttons["Sửa bản đồ"].tap()
        XCTAssertTrue(app.navigationBars["Sửa bản đồ"].waitForExistence(timeout: 5))
        sleep(6)
        shot("04-map-editor")
        app.buttons["Huỷ"].firstMatch.tap()

        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.navigationBars["Camera"].waitForExistence(timeout: 5))
        sleep(1)
        shot("05-cameras")

        app.buttons["Thêm camera"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["ANNKE C800"].waitForExistence(timeout: 5))
        shot("06-add-cameras")
        app.buttons["Đóng"].firstMatch.tap()

        app.staticTexts["Phòng khách"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Phóng to"].waitForExistence(timeout: 5))
        shot("07-camera-basic")
        app.descendants(matching: .any)["Hình camera"].firstMatch.doubleTap()
        let enlarged = app.buttons["Phóng hình, đang 2×"]
        XCTAssertTrue(enlarged.waitForExistence(timeout: 5))
        shot("29-camera-enlarged")
        enlarged.tap()
        XCTAssertTrue(enlarged.waitForNonExistence(timeout: 5))
        app.navigationBars.buttons.firstMatch.tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        app.buttons["Nâng cao"].firstMatch.tap()
        XCTAssertTrue(app.switches["Vượt hàng rào ảo"].waitForExistence(timeout: 5))
        shot("08-camera-advanced")

        app.tabBars.buttons["Sự kiện"].tap()
        XCTAssertTrue(app.navigationBars["Sự kiện"].waitForExistence(timeout: 5))
        shot("09-events")
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Có người")).firstMatch.tap()
        XCTAssertTrue(app.buttons["Xem trực tiếp"].waitForExistence(timeout: 5))
        sleep(1)
        shot("20-event")
        app.buttons["Xong"].firstMatch.tap()

        app.tabBars.buttons["Cài đặt"].tap()
        sleep(1)
        shot("22-settings")
        app.buttons["Người dùng"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["An"].waitForExistence(timeout: 5))
        shot("10-users")
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Giữ nhà"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Thêm lời nhắc"].waitForExistence(timeout: 5))
        shot("17-guard")
        app.buttons["Thêm lời nhắc"].tap()
        XCTAssertTrue(app.navigationBars["Thêm lời nhắc"].waitForExistence(timeout: 5))
        shot("18-guard-form")
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Trông chừng")).firstMatch.tap()
        app.buttons["Đồ đang phơi gặp mưa"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Nhìn mưa từ"].firstMatch.waitForExistence(timeout: 5))
        shot("36-guard-rain")
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Cá nhân hoá"].firstMatch.tap()
        XCTAssertTrue(app.switches["Trợ lý Nhà"].waitForExistence(timeout: 5))
        shot("14-arrange")
    }

    /// The sun hours of two places, and drawing a third.
    @MainActor
    func testWeather() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Sân trước"].firstMatch.waitForExistence(timeout: 10))
        app.staticTexts["Sân trước"].firstMatch.tap()
        let edit = app.buttons["Vẽ vùng"]
        // Short drags, so that the hours are not scrolled past.
        let list = app.collectionViews.firstMatch
        for _ in 0 ..< 8 where !(edit.exists && edit.isHittable) {
            list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.6)).press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.35)), withVelocity: .slow, thenHoldForDuration: 0.2)
        }
        XCTAssertTrue(app.staticTexts["Còn nắng khoảng 2 giờ 30 phút"].exists)
        shot("40-sun")
        edit.tap()
        let add = app.buttons["Thêm vùng"]
        XCTAssertTrue(add.waitForExistence(timeout: 5))
        add.tap()
        let box = app.descendants(matching: .any)["Vùng Chậu cây"].firstMatch
        XCTAssertTrue(box.waitForExistence(timeout: 5))
        let before = box.frame
        box.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.5)).press(forDuration: 0.1, thenDragTo: box.coordinate(withNormalizedOffset: CGVector(dx: 0.6, dy: 0.7)))
        XCTAssertGreaterThan(box.frame.minX, before.minX + 10)
        shot("41-sun-draw")
        app.buttons["Xoá vùng Chỗ để xe"].tap()
        XCTAssertTrue(app.descendants(matching: .any)["Vùng Chỗ để xe"].firstMatch.waitForNonExistence(timeout: 5))
        app.buttons["Lưu"].tap()
        XCTAssertTrue(app.staticTexts["Gần đây chỗ này không có nắng"].waitForExistence(timeout: 5))
        shot("42-weather")
        app.swipeUp()
        app.buttons["Sửa lời nhắc Dây phơi"].tap()
        XCTAssertTrue(app.staticTexts["Nhìn mưa từ"].firstMatch.waitForExistence(timeout: 5))
        app.buttons["Huỷ"].firstMatch.tap()
    }

    /// Two cameras at once, recordings, names on events, areas, and who may see what.
    @MainActor
    func testAreasNamesAndRecordings() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Cổng"].firstMatch.waitForExistence(timeout: 10))
        app.staticTexts["Cổng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Hai camera"].waitForExistence(timeout: 5))
        app.buttons["Hai camera"].tap()
        app.buttons["Phòng khách"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Phòng khách, hình nhỏ"].waitForExistence(timeout: 5))
        shot("23-two-cameras")
        app.buttons["Phòng khách, hình nhỏ"].tap()
        XCTAssertTrue(app.navigationBars["Phòng khách"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["Cổng, hình nhỏ"].exists)
        app.buttons["Đóng hình nhỏ"].tap()
        XCTAssertFalse(app.buttons["Cổng, hình nhỏ"].exists)
        app.buttons["Xem lại"].tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].waitForExistence(timeout: 10))
        app.buttons["Ngày trước"].tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].waitForExistence(timeout: 10))
        app.buttons["Sự kiện sau"].tap()
        sleep(1)
        shot("24-playback")

        app.tabBars.buttons["Sự kiện"].tap()
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "Có thể là Ba")).firstMatch.tap()
        XCTAssertTrue(app.buttons["Đúng"].waitForExistence(timeout: 5))
        shot("25-event-guess")
        app.buttons["Đúng"].tap()
        XCTAssertTrue(app.buttons["Bỏ tên Ba"].waitForExistence(timeout: 5))
        app.buttons["Xong"].firstMatch.tap()

        app.tabBars.buttons["Cài đặt"].tap()
        app.buttons["Người và đồ vật quen"].firstMatch.tap()
        XCTAssertTrue(app.staticTexts["Xe nhà"].waitForExistence(timeout: 5))
        shot("26-known")
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Khu vực"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Thêm khu vực"].waitForExistence(timeout: 5))
        shot("27-areas")
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Người dùng"].firstMatch.tap()
        app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "1 khu vực")).firstMatch.tap()
        XCTAssertTrue(app.switches.matching(NSPredicate(format: "label CONTAINS %@", "Tầng 1")).firstMatch.waitForExistence(timeout: 5))
        shot("28-access")
    }

    @MainActor
    func testRewind() {
        let app = launch("-demo")
        app.tabBars.buttons["Camera"].tap()
        XCTAssertTrue(app.staticTexts["Cổng"].firstMatch.waitForExistence(timeout: 10))
        app.staticTexts["Cổng"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Rewind"].waitForExistence(timeout: 5))
        app.buttons["Rewind"].tap()
        let go = app.buttons["Chỗ này đổi từ lúc nào?"]
        XCTAssertTrue(go.waitForExistence(timeout: 5))
        app.buttons["Khung lớn hơn"].tap()
        shot("32-rewind")
        go.tap()
        XCTAssertTrue(app.buttons["Đồng ý"].waitForExistence(timeout: 5))
        shot("38-ai-consent")
        app.buttons["Đồng ý"].tap()
        XCTAssertTrue(app.buttons["Dừng"].waitForExistence(timeout: 5))
        sleep(3)
        shot("33-rewind-search")
        let open = app.buttons["Xem đoạn này"]
        XCTAssertTrue(open.waitForExistence(timeout: 40))
        shot("34-rewind-found")
        open.tap()
        XCTAssertTrue(app.buttons["Tạm dừng"].waitForExistence(timeout: 10))
        shot("35-rewind-playing")
        app.buttons["Về kết quả Rewind"].tap()
        XCTAssertTrue(open.waitForExistence(timeout: 10))
    }

    @MainActor
    func testDarkAndLargeText() {
        var app = launch("-demo", "-dark")
        XCTAssertTrue(app.buttons["Trợ lý Nhà"].waitForExistence(timeout: 20))
        sleep(3)
        shot("11-home-dark")
        app.tabBars.buttons["Camera"].tap()
        app.staticTexts["Cổng"].firstMatch.tap()
        app.buttons["Nâng cao"].firstMatch.tap()
        sleep(1)
        shot("12-advanced-dark")
        app = launch("-demo", "-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityL")
        XCTAssertTrue(app.buttons["Trợ lý Nhà"].waitForExistence(timeout: 20))
        sleep(3)
        shot("13-home-large-text")
    }

    @MainActor
    func testLockHidesTheHome() {
        let app = launch("-demo", "-lock", "YES")
        let unlock = app.buttons.containing(NSPredicate(format: "label BEGINSWITH 'Mở khoá'")).firstMatch
        XCTAssertTrue(unlock.waitForExistence(timeout: 20))
        shot("21-lock")
        app.buttons["Đăng xuất"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Xem nhà mẫu"].waitForExistence(timeout: 5))
    }

    @MainActor
    func testHidingASection() {
        let app = launch("-demo")
        app.tabBars.buttons["Cài đặt"].tap()
        app.buttons["Cá nhân hoá"].firstMatch.tap()
        let toggle = app.switches["Trợ lý Nhà"]
        XCTAssertTrue(toggle.waitForExistence(timeout: 5))
        toggle.switches.firstMatch.tap()
        app.tabBars.buttons["Nhà"].tap()
        XCTAssertTrue(app.staticTexts["Vừa xảy ra"].waitForExistence(timeout: 10))
        XCTAssertFalse(app.buttons["Trợ lý Nhà"].exists)
    }

    /// Lists what Apple's own accessibility audit finds on each tab.
    @MainActor
    func testAccessibilityAudit() throws {
        let app = launch("-demo")
        XCTAssertTrue(app.buttons["Trợ lý Nhà"].waitForExistence(timeout: 20))
        for tab in ["Nhà", "Camera", "Sự kiện", "Cài đặt"] {
            app.tabBars.buttons[tab].tap()
            sleep(2)
            try app.performAccessibilityAudit { issue in
                print("AUDIT \(tab): \(issue.compactDescription) | \(issue.element?.label ?? "-")")
                return true
            }
        }
    }
}
