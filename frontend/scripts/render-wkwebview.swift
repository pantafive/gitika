// Renders every demo state in the system WKWebView, the engine the macOS app runs in.
// Usage: swift scripts/render-wkwebview.swift <site origin> <output directory>
import AppKit
import WebKit

struct RenderState: Decodable {
    let name: String
    let hash: String
    let scenarios: [String]?
    let steps: [AnyStep]?
}

struct AnyStep: Decodable, Encodable {
    let value: [String: StepValue]

    init(from decoder: Decoder) throws {
        value = try decoder.singleValueContainer().decode([String: StepValue].self)
    }

    func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(value)
    }
}

enum StepValue: Codable {
    case text(String)
    case number(Int)

    init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if let number = try? container.decode(Int.self) {
            self = .number(number)
        } else {
            self = .text(try container.decode(String.self))
        }
    }

    func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .text(let text): try container.encode(text)
        case .number(let number): try container.encode(number)
        }
    }
}

let size = NSSize(width: 460, height: 620)
let scale: CGFloat = 2
let schemes: [(name: String, appearance: NSAppearance.Name)] = [("light", .aqua), ("dark", .darkAqua)]
let renderDirectory = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("render")

@MainActor
final class Renderer: NSObject, WKNavigationDelegate {
    private let webView: WKWebView
    private let window: NSWindow
    private var navigation: CheckedContinuation<Void, Error>?

    init(initScript: String) {
        let configuration = WKWebViewConfiguration()
        configuration.userContentController.addUserScript(
            WKUserScript(source: initScript, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        webView = WKWebView(frame: NSRect(origin: .zero, size: size), configuration: configuration)
        window = NSWindow(
            contentRect: NSRect(origin: NSPoint(x: -10_000, y: -10_000), size: size),
            styleMask: [.borderless], backing: .buffered, defer: false)
        super.init()
        window.contentView = webView
        window.orderFrontRegardless()
        webView.navigationDelegate = self
    }

    func load(_ url: URL, appearance: NSAppearance.Name) async throws {
        webView.appearance = NSAppearance(named: appearance)
        try await withCheckedThrowingContinuation { continuation in
            navigation = continuation
            webView.load(URLRequest(url: url))
        }
    }

    func run(_ script: String, steps: String) async throws {
        _ = try await webView.evaluateJavaScript(script)
        _ = try await webView.callAsyncJavaScript(
            "await window.render(JSON.parse(steps))", arguments: ["steps": steps], contentWorld: .page)
    }

    func snapshot(to file: URL) async throws {
        let configuration = WKSnapshotConfiguration()
        configuration.snapshotWidth = NSNumber(value: Double(size.width * scale))
        let image = try await webView.takeSnapshot(configuration: configuration)
        guard
            let bitmap = NSBitmapImageRep(
                bitmapDataPlanes: nil, pixelsWide: Int(size.width * scale), pixelsHigh: Int(size.height * scale),
                bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)
        else { throw RenderError.snapshot }
        let pixels = NSSize(width: size.width * scale, height: size.height * scale)
        bitmap.size = pixels
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        image.draw(in: NSRect(origin: .zero, size: pixels))
        NSGraphicsContext.restoreGraphicsState()
        guard let png = bitmap.representation(using: .png, properties: [:]) else { throw RenderError.snapshot }
        try png.write(to: file)
    }

    nonisolated func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        MainActor.assumeIsolated { finish(nil) }
    }

    nonisolated func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        MainActor.assumeIsolated { finish(error) }
    }

    nonisolated func webView(
        _ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error
    ) {
        MainActor.assumeIsolated { finish(error) }
    }

    private func finish(_ error: Error?) {
        guard let navigation else { return }
        self.navigation = nil
        if let error { navigation.resume(throwing: error) } else { navigation.resume() }
    }
}

enum RenderError: Error {
    case usage
    case snapshot
}

@MainActor
func renderAll() async throws {
    let arguments = CommandLine.arguments
    guard arguments.count == 3, let origin = URL(string: arguments[1]) else { throw RenderError.usage }
    let output = URL(fileURLWithPath: arguments[2], isDirectory: true)
    try FileManager.default.createDirectory(at: output, withIntermediateDirectories: true)

    // The states a demo content module defines, else the few the built-in content can show.
    let statesFile = ProcessInfo.processInfo.environment["GITIKA_DEMO_STATES"].map { URL(fileURLWithPath: $0) }
        ?? renderDirectory.appendingPathComponent("states.json")
    let states = try JSONDecoder().decode([RenderState].self, from: Data(contentsOf: statesFile))
    let initScript = try String(contentsOf: renderDirectory.appendingPathComponent("init.js"), encoding: .utf8)
    let driver = try String(contentsOf: renderDirectory.appendingPathComponent("driver.js"), encoding: .utf8)
    let renderer = Renderer(initScript: initScript)

    for scheme in schemes {
        for (index, state) in states.enumerated() {
            var components = URLComponents(url: origin, resolvingAgainstBaseURL: false)!
            components.queryItems =
                [URLQueryItem(name: "state", value: state.name)]
                + (state.scenarios ?? []).map { URLQueryItem(name: "demo", value: $0) }
            components.fragment = state.hash
            try await renderer.load(components.url!, appearance: scheme.appearance)
            let steps = String(decoding: try JSONEncoder().encode(state.steps ?? []), as: UTF8.self)
            try await renderer.run(driver, steps: steps)
            let name = String(format: "%@-%02d-%@.png", scheme.name, index + 1, state.name)
            try await renderer.snapshot(to: output.appendingPathComponent(name))
        }
    }
    print("wkwebview: \(output.path)")
}

let application = NSApplication.shared
application.setActivationPolicy(.prohibited)
Task { @MainActor in
    do {
        try await renderAll()
        exit(0)
    } catch {
        FileHandle.standardError.write("render failed: \(error)\n".data(using: .utf8)!)
        exit(1)
    }
}
application.run()
