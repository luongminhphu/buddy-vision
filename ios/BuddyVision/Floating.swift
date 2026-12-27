import AVKit
import SwiftUI

/// One or two cameras in the small window of iOS that stays above other apps. iOS lets an app fill that window with views of its
/// own only the way video calls do, and pictures of several cameras need that. The pictures are streams of their own, so the
/// window goes on when the camera's page is left.
@Observable final class Floating: NSObject, AVPictureInPictureControllerDelegate {
    static let shared = Floating()
    static let isSupported = AVPictureInPictureController.isPictureInPictureSupported()
    static let most = 2

    private(set) var isOn = false
    var error: Error?
    @ObservationIgnored let source = UIView() // where the window grows from: the picture on the camera's page
    @ObservationIgnored private var window: AVPictureInPictureController?

    func start(_ api: API, _ cameras: [Camera], _ lock: AppLock) {
        stop()
        let content = AVPictureInPictureVideoCallViewController()
        let host = UIHostingController(rootView: FloatingView(api: api, cameras: cameras).environment(lock).environment(\.scenePhase, .active))
        host.safeAreaRegions = []
        content.addChild(host)
        host.view.frame = content.view.bounds
        host.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        content.view.addSubview(host.view)
        host.didMove(toParent: content)
        content.preferredContentSize = CGSize(width: 320, height: 180 * cameras.count)
        let window = AVPictureInPictureController(contentSource: .init(activeVideoCallSourceView: source, contentViewController: content))
        window.delegate = self
        (self.window, isOn) = (window, true)
        Task {
            for _ in 0 ..< 30 where !window.isPictureInPicturePossible { try? await Task.sleep(for: .milliseconds(100)) } // iOS takes a moment to get ready
            guard self.window === window else { return }
            if window.isPictureInPicturePossible { window.startPictureInPicture() } else { fail() }
        }
    }

    func stop() {
        window?.stopPictureInPicture()
        (window, isOn) = (nil, false) // the streams end with their views
    }

    private func fail() {
        stop()
        error = APIError(code: "floating", message: tr("iPhone chưa mở được cửa sổ nổi. Hãy xem Hình trong hình có đang bật trong Cài đặt của iPhone, mục Cài đặt chung."))
    }

    func pictureInPictureController(_: AVPictureInPictureController, failedToStartPictureInPictureWithError _: Error) { fail() }
    func pictureInPictureControllerDidStopPictureInPicture(_ old: AVPictureInPictureController) { if old === window { (window, isOn) = (nil, false) } }
    func pictureInPictureController(_: AVPictureInPictureController, restoreUserInterfaceForPictureInPictureStopWithCompletionHandler done: @escaping (Bool) -> Void) { done(true) }
}

/// What is in that window. Nothing there can be pressed.
private struct FloatingView: View {
    let api: API
    @State var cameras: [Camera]

    var body: some View {
        VStack(spacing: 2) {
            ForEach(cameras) { camera in
                LivePlayer(api: api, camera: camera, profiles: [], small: true, stays: true)
                    .overlay(alignment: .bottomLeading) { CameraName(name: camera.name) }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity).background(.black)
        .task { // a camera that gets covered goes dark here too
            while (try? await Task.sleep(for: .seconds(5))) != nil {
                guard let fresh: [Camera] = try? await api.get("/api/cameras") else { continue }
                cameras = cameras.compactMap { old in fresh.first { $0.id == old.id } } // one that is gone, or no longer theirs to see, leaves
                if cameras.isEmpty { Floating.shared.stop() }
            }
        }
    }
}

struct CameraName: View {
    var name: String

    var body: some View {
        Text(name).font(.footnote.weight(.semibold)).lineLimit(1).foregroundStyle(.white)
            .padding(.horizontal, 6).padding(.vertical, 2).background(.black.opacity(0.68), in: .rect(cornerRadius: 6)).padding(4)
    }
}

struct FloatingSource: UIViewRepresentable {
    /// Moves between pages, as the surface of NowVideo does.
    func makeUIView(context _: Context) -> UIView { UIView() }
    func updateUIView(_ view: UIView, context _: Context) {
        let source = Floating.shared.source
        guard source.superview !== view else { return }
        source.frame = view.bounds
        source.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(source)
    }
}
