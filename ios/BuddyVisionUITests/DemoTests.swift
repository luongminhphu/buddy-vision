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
        app.buttons["Xong"].firstMatch.tap()

        app.staticTexts["Phòng khách"].firstMatch.tap()
        XCTAssertTrue(app.buttons["Phóng to"].waitForExistence(timeout: 5))
        shot("07-camera-basic")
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
        app.buttons["Huỷ"].firstMatch.tap()
        app.navigationBars.buttons.firstMatch.tap()
        app.buttons["Cá nhân hoá"].firstMatch.tap()
        XCTAssertTrue(app.switches["Trợ lý Nhà"].waitForExistence(timeout: 5))
        shot("14-arrange")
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
