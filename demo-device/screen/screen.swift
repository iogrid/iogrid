// screen <udid> <longest side> <pictures a second> <kbit a second>
//
// The screen, the fingers and the keys of a simulated iPhone, for the program demo-device beside
// it, which talks to the network. No window, no Simulator.app, no rights for screen recording or
// accessibility. It reads the picture out of the simulator's own memory and gives touches to the
// simulator's own input service, with the private frameworks of Xcode, as tapflow (MIT) and baguette
// (Apache-2.0) do it: THIRD_PARTY.md. Tried with Xcode 26.5 on macOS 26 without a desktop session.
//
// Standard output: [length, 4 bytes, big endian][kind][flags][data], length = data + 2.
//   kind 1 = H.264, one picture (Annex B, parameter sets before a key frame), 2 = JPEG,
//   3 = a line of JSON: {"ready":true}, {"width":800,"height":1744,"codec":"avc1.42e028"} before the first
//   picture of that form. Flag 1 = key frame.
// Standard input, one order a line:
//   touch down|move|up <finger 0 or 1> <x> <y>    parts of the picture as it is shown, 0 to 1
//   press <usage of the HID table 7> <shift, control...: bits>
//   show    from now on pictures are sent; until then nobody sees the phone
//   turn portrait|landscape | keyframe | kbps <n> | codec h264|jpeg
//   connect   iOS is ready: from now on it takes fingers, and keys from a cable
//   whole     the phone is his who sees it: a finger from the lower or the upper edge is iOS's, and there is `home`
//   home      the way to the home screen
// The end of standard input ends it. Standard error: what went wrong, never what was typed.

import Accelerate
import CoreGraphics
import CoreMedia
import CoreVideo
import Foundation
import IOSurface
import ImageIO
import Metal
import ObjectiveC
import VideoToolbox

func note(_ text: String) { fputs("screen: \(text)\n", stderr) }

/// Where the time until `ready` goes: this program starts beside iOS, on a machine that has nothing left.
let begun = DispatchTime.now().uptimeNanoseconds
var steps: [String] = []
func step(_ name: String) {
    steps.append("\(name) \(Double((DispatchTime.now().uptimeNanoseconds - begun) / 100_000_000) / 10)")
}

func fail(_ text: String) -> Never {
    note(text)
    exit(1)
}

// Not a guard on its own: what that binds at the top of a file is no global, and a class cannot use it.
let (udid, longest, fps, firstKbps): (String, Int, Double, Int) = {
    let words = CommandLine.arguments
    guard words.count == 5, let longest = Int(words[2]), let fps = Double(words[3]), let kbps = Int(words[4]),
          longest > 0, fps > 0, fps <= 60, kbps > 0
    else { fail("usage: screen <udid> <longest side> <pictures a second> <kbit a second>") }
    return (words[1], longest, fps, kbps)
}()

// MARK: - Xcode's frameworks

func developerFolder() -> String {
    let pipe = Pipe()
    let task = Process()
    task.executableURL = URL(fileURLWithPath: "/usr/bin/xcode-select")
    task.arguments = ["-p"]
    task.standardOutput = pipe
    guard (try? task.run()) != nil else { return "/Applications/Xcode.app/Contents/Developer" }
    let said = pipe.fileHandleForReading.readDataToEndOfFile()
    task.waitUntilExit()
    return String(decoding: said, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
}

let developer = developerFolder()

guard dlopen("/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator", RTLD_NOW | RTLD_GLOBAL) != nil
else { fail("CoreSimulator does not load") }

let simulatorKit: UnsafeMutableRawPointer = {
    // Xcode 27 has it in Contents/SharedFrameworks, the ones before in the developer folder.
    let contents = (developer as NSString).deletingLastPathComponent
    for folder in [developer + "/Library/PrivateFrameworks", contents + "/SharedFrameworks"] {
        if let handle = dlopen(folder + "/SimulatorKit.framework/SimulatorKit", RTLD_NOW | RTLD_GLOBAL) { return handle }
    }
    fail("SimulatorKit does not load from \(developer)")
}()

step("frameworks")

func symbol<T>(_ name: String, in handle: UnsafeMutableRawPointer?) -> T {
    guard let found = dlsym(handle, name) else { fail("this Xcode has no \(name)") }
    return unsafeBitCast(found, to: T.self)
}

func ask(_ type: AnyClass, _ name: String, _ argument: AnyObject) -> NSObject? {
    let selector = NSSelectorFromString(name)
    guard let meta = object_getClass(type), let code = class_getMethodImplementation(meta, selector) else { return nil }
    typealias Call = @convention(c) (AnyClass, Selector, AnyObject, AutoreleasingUnsafeMutablePointer<NSError?>) -> AnyObject?
    var error: NSError?
    return unsafeBitCast(code, to: Call.self)(type, selector, argument, &error) as? NSObject
}

func ask(_ object: NSObject, _ name: String) -> NSObject? {
    let selector = NSSelectorFromString(name)
    guard let code = class_getMethodImplementation(type(of: object), selector) else { return nil }
    typealias Call = @convention(c) (AnyObject, Selector, AutoreleasingUnsafeMutablePointer<NSError?>) -> AnyObject?
    var error: NSError?
    return unsafeBitCast(code, to: Call.self)(object, selector, &error) as? NSObject
}

let phone: NSObject = {
    guard let service = NSClassFromString("SimServiceContext"),
          let context = ask(service, "sharedServiceContextForDeveloperDir:error:", developer as NSString),
          let set = ask(context, "defaultDeviceSetWithError:"),
          let all = set.value(forKey: "availableDevices") as? [NSObject],
          let one = all.first(where: { ($0.value(forKey: "UDID") as? NSUUID)?.uuidString == udid })
    else { fail("there is no phone \(udid)") }
    return one
}()

/// The picture outlives the phone, so it has to be asked. 3 = it runs.
func phoneRuns() -> Bool {
    guard let state = phone.value(forKey: "state") as? NSNumber else { return true }
    return state.uintValue == 3
}
guard phoneRuns() else { fail("the phone does not run") }
step("phone")

// MARK: - What goes out

let output = FileHandle.standardOutput
let writing = DispatchQueue(label: "writing", qos: .userInteractive)

func send(_ kind: UInt8, _ flags: UInt8, _ data: Data) {
    var length = UInt32(data.count + 2).bigEndian
    var whole = Data(bytes: &length, count: 4)
    whole.append(kind)
    whole.append(flags)
    whole.append(data)
    writing.async { output.write(whole) }
}

struct Form: Equatable {
    var width: Int
    var height: Int
    var codec: String
}
/// What was said last. Only the queue `announcing` touches it.
var said: Form?
let announcing = DispatchQueue(label: "announcing", qos: .userInteractive)

/// Sends a picture, and before it its form, when that is a new one.
func show(_ kind: UInt8, _ key: Bool, _ data: Data, _ form: Form?) {
    announcing.async {
        if let form = form, form != said {
            said = form
            send(3, 0, Data("{\"width\":\(form.width),\"height\":\(form.height),\"codec\":\"\(form.codec)\"}".utf8))
        }
        send(kind, key ? 1 : 0, data)
    }
}

// MARK: - The picture

/// Everything about the picture happens on this queue.
let work = DispatchQueue(label: "picture", qos: .userInteractive)

/// Copies the live picture on the GPU: 12 MB that no processor has to read.
final class Copier {
    private let device: MTLDevice
    private let queue: MTLCommandQueue
    private var from: (id: IOSurfaceID, texture: MTLTexture)?
    private var to: (buffer: CVPixelBuffer, texture: MTLTexture)?

    init?() {
        guard let device = MTLCreateSystemDefaultDevice(), let queue = device.makeCommandQueue() else { return nil }
        self.device = device
        self.queue = queue
    }

    func copy(_ surface: IOSurface, into buffer: CVPixelBuffer) -> Bool {
        let width = IOSurfaceGetWidth(surface)
        let height = IOSurfaceGetHeight(surface)
        // Metal ends the program when a row has a length that it cannot take.
        let step = device.minimumLinearTextureAlignment(for: .bgra8Unorm)
        guard IOSurfaceGetPixelFormat(surface) == kCVPixelFormatType_32BGRA,
              IOSurfaceGetBytesPerRow(surface) % step == 0, CVPixelBufferGetBytesPerRow(buffer) % step == 0,
              let source = texture(surface, width, height), let target = texture(buffer, width, height),
              let commands = queue.makeCommandBuffer(), let blit = commands.makeBlitCommandEncoder()
        else { return false }
        blit.copy(from: source, to: target)
        blit.endEncoding()
        commands.commit()
        commands.waitUntilCompleted()
        return commands.status == .completed
    }

    private func texture(_ surface: IOSurface, _ width: Int, _ height: Int) -> MTLTexture? {
        let id = IOSurfaceGetID(surface)
        if let known = from, known.id == id { return known.texture }
        guard let made = device.makeTexture(descriptor: form(width, height, .shaderRead), iosurface: surface, plane: 0) else { return nil }
        from = (id, made)
        return made
    }

    private func texture(_ buffer: CVPixelBuffer, _ width: Int, _ height: Int) -> MTLTexture? {
        if let known = to, known.buffer === buffer { return known.texture }
        guard let surface = CVPixelBufferGetIOSurface(buffer)?.takeUnretainedValue(),
              let made = device.makeTexture(descriptor: form(width, height, .shaderWrite), iosurface: surface, plane: 0)
        else { return nil }
        to = (buffer, made)
        return made
    }

    private func form(_ width: Int, _ height: Int, _ use: MTLTextureUsage) -> MTLTextureDescriptor {
        let d = MTLTextureDescriptor.texture2DDescriptor(pixelFormat: .bgra8Unorm, width: width, height: height, mipmapped: false)
        d.usage = use
        d.storageMode = .shared
        return d
    }
}

func makeBuffer(_ width: Int, _ height: Int) -> CVPixelBuffer {
    var made: CVPixelBuffer?
    CVPixelBufferCreate(kCFAllocatorDefault, width, height, kCVPixelFormatType_32BGRA,
                        [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary, &made)
    guard let buffer = made else { fail("no memory for a picture of \(width)x\(height)") }
    return buffer
}

func locked<T>(_ buffer: CVPixelBuffer, _ flags: CVPixelBufferLockFlags, _ act: (vImage_Buffer) -> T) -> T {
    CVPixelBufferLockBaseAddress(buffer, flags)
    defer { CVPixelBufferUnlockBaseAddress(buffer, flags) }
    return act(vImage_Buffer(data: CVPixelBufferGetBaseAddress(buffer), height: vImagePixelCount(CVPixelBufferGetHeight(buffer)),
                             width: vImagePixelCount(CVPixelBufferGetWidth(buffer)), rowBytes: CVPixelBufferGetBytesPerRow(buffer)))
}

/// From the live picture to the one that is packed: copied whole, made smaller, turned.
final class Maker {
    private let copier = Copier()
    private var transfer: VTPixelTransferSession?
    private var copy: CVPixelBuffer?
    private var small: CVPixelBuffer?
    private var turned: CVPixelBuffer?
    /// The number of the drawing that the last copy shows; nil when it was drawn into meanwhile.
    private(set) var seed: UInt32?

    /// Width and height as shown, in whole macro blocks: some decoders show the rest as a green edge.
    static func size(_ surface: IOSurface, longest: Int, landscape: Bool) -> (Int, Int) {
        let width = IOSurfaceGetWidth(surface)
        let height = IOSurfaceGetHeight(surface)
        let part = min(1, Double(longest) / Double(max(width, height)))
        let w = max(16, Int(Double(width) * part) & ~15)
        let h = max(16, Int(Double(height) * part) & ~15)
        return landscape ? (h, w) : (w, h)
    }

    func picture(_ surface: IOSurface, width: Int, height: Int, landscape: Bool) -> CVPixelBuffer? {
        let whole = kept(&copy, IOSurfaceGetWidth(surface), IOSurfaceGetHeight(surface))
        snapshot(surface, into: whole)
        let upright = kept(&small, landscape ? height : width, landscape ? width : height)
        guard shrink(whole, into: upright) else { return nil }
        guard landscape else { return upright }
        // The picture stays upright in the simulator when the phone is turned; its lower edge comes to the left.
        let wide = kept(&turned, width, height)
        let failed = locked(upright, .readOnly) { source in
            locked(wide, []) { target -> vImage_Error in
                var from = source
                var to = target
                var black: [UInt8] = [0, 0, 0, 255]
                return vImageRotate90_ARGB8888(&from, &to, UInt8(kRotate90DegreesClockwise), &black, vImage_Flags(kvImageNoFlags))
            }
        }
        return failed == kvImageNoError ? wide : nil
    }

    private func kept(_ place: inout CVPixelBuffer?, _ width: Int, _ height: Int) -> CVPixelBuffer {
        if let old = place, CVPixelBufferGetWidth(old) == width, CVPixelBufferGetHeight(old) == height { return old }
        let new = makeBuffer(width, height)
        place = new
        return new
    }

    /// The simulator draws into one memory while it is read. The number of the drawing before and after the
    /// copy tells whether a part of the next picture is in it; then it is copied again.
    private func snapshot(_ surface: IOSurface, into buffer: CVPixelBuffer) {
        for _ in 0..<4 {
            let before = IOSurfaceGetSeed(surface)
            if copier?.copy(surface, into: buffer) != true { byProcessor(surface, into: buffer) }
            seed = IOSurfaceGetSeed(surface) == before ? before : nil
            if seed != nil { return }
        }
    }

    private func byProcessor(_ surface: IOSurface, into buffer: CVPixelBuffer) {
        IOSurfaceLock(surface, .readOnly, nil)
        defer { IOSurfaceUnlock(surface, .readOnly, nil) }
        let from = IOSurfaceGetBaseAddress(surface)
        let step = IOSurfaceGetBytesPerRow(surface)
        locked(buffer, []) { target in
            for row in 0..<Int(target.height) {
                memcpy(target.data + row * target.rowBytes, from + row * step, min(step, target.rowBytes))
            }
        }
    }

    private func shrink(_ whole: CVPixelBuffer, into upright: CVPixelBuffer) -> Bool {
        if transfer == nil { VTPixelTransferSessionCreate(allocator: kCFAllocatorDefault, pixelTransferSessionOut: &transfer) }
        if let transfer = transfer, VTPixelTransferSessionTransferImage(transfer, from: whole, to: upright) == noErr { return true }
        return locked(whole, .readOnly) { source in
            locked(upright, []) { target in
                var from = source
                var to = target
                return vImageScale_ARGB8888(&from, &to, nil, vImage_Flags(kvImageNoFlags)) == kvImageNoError
            }
        }
    }
}

// MARK: - H.264

/// Asked for by the other side, or owed because one was lost. On `work`.
var keyWanted = true
/// What is packed now is for nobody. On `work`; the encoder answers before `pack` is over.
var rehearsing = false
/// How often one after the other no picture came out. On `work`.
var failures = 0

/// The encoder is a program of its own that macOS can end, and then its session is of no use any more: the next picture gets
/// a new one. When that does not help either this program ends, with one line, and the one beside it starts it again.
func failed(_ why: String) {
    failures += 1
    if failures == 1 { note("\(why); another try") }
    if failures == 30 { fail(why) }
    encoder = nil
    keyWanted = true
}

final class Encoder {
    let width: Int
    let height: Int
    private let session: VTCompressionSession

    init?(width: Int, height: Int, kbps: Int) {
        var made: VTCompressionSession?
        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault, width: Int32(width), height: Int32(height), codecType: kCMVideoCodecType_H264,
            encoderSpecification: nil, imageBufferAttributes: nil, compressedDataAllocator: nil,
            outputCallback: Encoder.packed, refcon: nil, compressionSessionOut: &made)
        guard status == noErr, let session = made else {
            note("no encoder for \(width)x\(height): \(status)")
            return nil
        }
        self.session = session
        self.width = width
        self.height = height
        set(kVTCompressionPropertyKey_RealTime, kCFBooleanTrue)
        set(kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse)
        set(kVTCompressionPropertyKey_ProfileLevel, kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel) // each browser takes it directly, too
        // No key frame by itself: who needs one asks.
        set(kVTCompressionPropertyKey_MaxKeyFrameInterval, NSNumber(value: 1_000_000))
        set(kVTCompressionPropertyKey_ExpectedFrameRate, NSNumber(value: fps))
        set(kVTCompressionPropertyKey_ColorPrimaries, kCVImageBufferColorPrimaries_ITU_R_709_2)
        set(kVTCompressionPropertyKey_TransferFunction, kCVImageBufferTransferFunction_ITU_R_709_2)
        set(kVTCompressionPropertyKey_YCbCrMatrix, kCVImageBufferYCbCrMatrix_ITU_R_709_2)
        rate(kbps)
        VTCompressionSessionPrepareToEncodeFrames(session)
    }

    deinit { VTCompressionSessionInvalidate(session) }

    private func set(_ key: CFString, _ value: CFTypeRef) {
        let status = VTSessionSetProperty(session, key: key, value: value)
        if status != noErr { note("the encoder does not take \(key): \(status)") }
    }

    func rate(_ kbps: Int) { set(kVTCompressionPropertyKey_AverageBitRate, NSNumber(value: kbps * 1000)) }

    func pack(_ picture: CVPixelBuffer, key: Bool) -> Bool {
        let time = CMTime(value: CMTimeValue(DispatchTime.now().uptimeNanoseconds / 1000), timescale: 1_000_000)
        let options: CFDictionary? = key ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary : nil
        let status = VTCompressionSessionEncodeFrame(session, imageBuffer: picture, presentationTimeStamp: time, duration: .invalid,
                                                     frameProperties: options, sourceFrameRefcon: nil, infoFlagsOut: nil)
        // The next picture is written into the same memory, so this one has to be done.
        VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
        return status == noErr
    }

    private static let packed: VTCompressionOutputCallback = { _, _, status, _, sample in
        guard status == noErr, let sample = sample, CMSampleBufferDataIsReady(sample) else {
            // Without an error it has left one out. That may have been the key frame that somebody waits for.
            work.async { if status == noErr { keyWanted = true } else { failed("the encoder packs no picture: \(status)") } }
            return
        }
        failures = 0
        if rehearsing { return }
        var key = true
        if let all = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]],
           let not = all.first?[kCMSampleAttachmentKey_NotSync] as? Bool { key = !not }
        var data = Data()
        var form: Form?
        if key, let format = CMSampleBufferGetFormatDescription(sample) {
            var count = 0
            var index = 0
            repeat {
                var place: UnsafePointer<UInt8>?
                var size = 0
                guard CMVideoFormatDescriptionGetH264ParameterSetAtIndex(
                    format, parameterSetIndex: index, parameterSetPointerOut: &place, parameterSetSizeOut: &size,
                    parameterSetCountOut: &count, nalUnitHeaderLengthOut: nil) == noErr, let bytes = place else { break }
                data.append(contentsOf: [0, 0, 0, 1])
                data.append(bytes, count: size)
                if index == 0, size > 3 {
                    let size = CMVideoFormatDescriptionGetDimensions(format)
                    form = Form(width: Int(size.width), height: Int(size.height),
                                codec: String(format: "avc1.%02x%02x%02x", bytes[1], bytes[2], bytes[3]))
                }
                index += 1
            } while index < count
        }
        guard let block = CMSampleBufferGetDataBuffer(sample) else { return }
        var length = 0
        var start: UnsafeMutablePointer<Int8>?
        guard CMBlockBufferGetDataPointer(block, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &length, dataPointerOut: &start) == noErr,
              let first = start else { return }
        let bytes = UnsafeRawPointer(first).assumingMemoryBound(to: UInt8.self)
        // Apple writes the length in front of each part, a browser wants 0 0 0 1 there.
        var at = 0
        while at + 4 <= length {
            var size: UInt32 = 0
            memcpy(&size, bytes + at, 4)
            let part = Int(UInt32(bigEndian: size))
            at += 4
            if part == 0 || at + part > length { break }
            data.append(contentsOf: [0, 0, 0, 1])
            data.append(bytes + at, count: part)
            at += part
        }
        show(1, key, data, form)
    }
}

/// For a browser that cannot show H.264: a picture for itself, smaller and less often.
func jpeg(_ picture: CVPixelBuffer) -> Data? {
    let image: CGImage? = locked(picture, .readOnly) { b in
        CGContext(data: b.data, width: Int(b.width), height: Int(b.height), bitsPerComponent: 8, bytesPerRow: b.rowBytes,
                  space: CGColorSpaceCreateDeviceRGB(),
                  bitmapInfo: CGImageAlphaInfo.noneSkipFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue)?.makeImage()
    }
    let data = NSMutableData()
    guard let image = image, let to = CGImageDestinationCreateWithData(data, "public.jpeg" as CFString, 1, nil) else { return nil }
    CGImageDestinationAddImage(to, image, [kCGImageDestinationLossyCompressionQuality: 0.5] as CFDictionary)
    return CGImageDestinationFinalize(to) ? data as Data : nil
}

// MARK: - When a picture is sent

let maker = Maker()
var shown = false
var encoder: Encoder?
var surface: IOSurface?
var landscape = false
var asJPEG = false
var kbps = firstKbps
var sentSeed: UInt32?
var sentAt: UInt64 = 0
/// After the last change three more pictures: a moving picture is packed roughly, and they make it sharp.
var sharper = 0
var keep: [AnyObject] = []

func nanoseconds() -> UInt64 { return DispatchTime.now().uptimeNanoseconds }

/// A blank picture of the size of an iPhone 17 goes the whole way. The first one waits for the GPU, the scaler and the
/// encoder, which macOS starts as a program of its own: 1.3 to 7.9 s on a machine that is busy with the start of iOS. The
/// visitor would wait for that when all else is ready.
func rehearse() {
    let buffer = makeBuffer(1206, 2622)
    guard let memory = CVPixelBufferGetIOSurface(buffer)?.takeUnretainedValue() else { return }
    let blank = unsafeBitCast(memory, to: IOSurface.self)
    let (width, height) = Maker.size(blank, longest: longest, landscape: false)
    guard let picture = maker.picture(blank, width: width, height: height, landscape: false) else { return }
    rehearsing = true
    defer { rehearsing = false }
    if let first = Encoder(width: width, height: height, kbps: kbps), first.pack(picture, key: true) { encoder = first }
}
work.async { rehearse() }

let screens: [NSObject] = {
    var all: [NSObject] = []
    // Right after the start of the phone they may not be there yet.
    for _ in 0..<30 where all.isEmpty {
        if let io = phone.perform(NSSelectorFromString("io"))?.takeUnretainedValue() as? NSObject {
            io.perform(NSSelectorFromString("updateIOPorts"))
            for port in (io.value(forKey: "deviceIOPorts") as? [NSObject]) ?? [] {
                let name = NSSelectorFromString("portIdentifier")
                guard port.responds(to: name), let id = port.perform(name)?.takeUnretainedValue(), "\(id)" == "com.apple.framebuffer.display",
                      let screen = port.perform(NSSelectorFromString("descriptor"))?.takeUnretainedValue() as? NSObject,
                      screen.responds(to: NSSelectorFromString("framebufferSurface")) else { continue }
                all.append(screen)
            }
        }
        if all.isEmpty { Thread.sleep(forTimeInterval: 0.3) }
    }
    if all.isEmpty { fail("the phone has no screen") }
    return all
}()

func findSurface() {
    let found = screens.compactMap { $0.perform(NSSelectorFromString("framebufferSurface"))?.takeUnretainedValue() }
        .map { unsafeBitCast($0, to: IOSurface.self) }
    surface = found.max { IOSurfaceGetWidth($0) * IOSurfaceGetHeight($0) < IOSurfaceGetWidth($1) * IOSurfaceGetHeight($1) }
}

/// Whether nothing is on the glass but the clock: iOS can start an app and not show it. A black app is not that, it has the
/// bar of iOS at its lower edge (measured with iOS 26.5: every point is 0 then, and with an app the bar has 33 or more).
func isDark(_ surface: IOSurface) -> Bool {
    guard IOSurfaceGetPixelFormat(surface) == kCVPixelFormatType_32BGRA else { return false }
    IOSurfaceLock(surface, .readOnly, nil)
    defer { IOSurfaceUnlock(surface, .readOnly, nil) }
    let from = IOSurfaceGetBaseAddress(surface).assumingMemoryBound(to: UInt8.self)
    let (width, height, step) = (IOSurfaceGetWidth(surface), IOSurfaceGetHeight(surface), IOSurfaceGetBytesPerRow(surface))
    // The bar is 15 points of the picture high and 400 wide. The clock is in the uppermost part.
    for y in stride(from: height - 5, to: height * 8 / 100, by: -11) {
        for x in stride(from: 5, to: width, by: 11) {
            let point = from + y * step + x * 4
            if max(point[0], point[1], point[2]) > 12 { return false }
        }
    }
    return true
}

/// What was said last about that, and the number of the drawing it was said of.
var dark: Bool?
var darkSeed: UInt32?

func sayDark() {
    guard let surface = surface, IOSurfaceGetSeed(surface) != darkSeed else { return }
    darkSeed = IOSurfaceGetSeed(surface)
    let now = isDark(surface)
    if now != dark {
        dark = now
        send(3, 0, Data("{\"dark\":\(now)}".utf8))
    }
}

let later = DispatchSource.makeTimerSource(flags: .strict, queue: work)

/// Sends a picture when one is owed: something has changed, somebody has asked, or it can become sharper.
/// Never two within one interval; what changes in between waits for its end.
let look: () -> Void = {
    guard shown, let surface = surface else { return }
    let now = nanoseconds()
    let changed = sentSeed == nil || IOSurfaceGetSeed(surface) != sentSeed
    let waits: [UInt64] = [600_000_000, 300_000_000, 120_000_000]
    let sharpen = !asJPEG && sharper > 0 && now - sentAt >= waits[sharper - 1]
    guard changed || keyWanted || sharpen else { return }
    // One millisecond less: the simulator draws every 16.7 ms, and 33.2 must not wait for the next one.
    let interval = UInt64(1_000_000_000 / (asJPEG ? 10 : fps)) - 1_000_000
    if sentAt != 0, now - sentAt < interval {
        later.schedule(deadline: DispatchTime(uptimeNanoseconds: sentAt + interval), leeway: .nanoseconds(0))
        return
    }
    sentAt = now
    let (width, height) = Maker.size(surface, longest: asJPEG ? min(longest, 1312) : longest, landscape: landscape)
    guard let picture = maker.picture(surface, width: width, height: height, landscape: landscape) else {
        return failed("no copy of the picture")
    }
    if asJPEG {
        guard let data = jpeg(picture) else { return failed("no JPEG of the picture") }
        failures = 0
        show(2, true, data, Form(width: width, height: height, codec: "jpeg"))
        keyWanted = false
    } else {
        if encoder == nil || encoder?.width != width || encoder?.height != height {
            encoder = Encoder(width: width, height: height, kbps: kbps)
            keyWanted = true
        }
        let key = keyWanted
        keyWanted = false
        guard encoder?.pack(picture, key: key) == true else { return failed("the encoder takes no picture") }
    }
    sentSeed = maker.seed
    sharper = changed || keyWanted ? 3 : max(0, sharper - 1)
}

later.setEventHandler { look() }
later.schedule(deadline: .distantFuture)
later.resume()

for screen in screens {
    let name = NSSelectorFromString("registerScreenCallbacksWithUUID:callbackQueue:frameCallback:surfacesChangedCallback:propertiesChangedCallback:")
    guard screen.responds(to: name), let code = class_getMethodImplementation(type(of: screen), name) else {
        note("this Xcode does not say when the phone draws, so there are ten looks a second")
        continue
    }
    let drawn: @convention(block) () -> Void = { work.async { look() } }
    let other: @convention(block) () -> Void = { work.async { findSurface(); look() } }
    let nothing: @convention(block) () -> Void = {}
    keep += [drawn as AnyObject, other as AnyObject, nothing as AnyObject]
    typealias Call = @convention(c) (AnyObject, Selector, AnyObject, AnyObject, AnyObject, AnyObject, AnyObject) -> Void
    unsafeBitCast(code, to: Call.self)(screen, name, NSUUID(), work as AnyObject, drawn as AnyObject, other as AnyObject, nothing as AnyObject)
}

let tick = DispatchSource.makeTimerSource(queue: work)
var ticks = 0
tick.schedule(deadline: .now(), repeating: .milliseconds(100))
tick.setEventHandler {
    ticks += 1
    if surface == nil || ticks % 10 == 0 {
        guard phoneRuns() else { fail("the phone does not run any more") }
        findSurface()
    }
    sayDark()
    look()
}

// MARK: - Fingers and keys

/// Everything that goes into the phone happens on this queue, in the order in which it came.
let hands = DispatchQueue(label: "hands", qos: .userInteractive)

typealias Message = UnsafeMutableRawPointer
typealias MakeDigitizer = @convention(c) (OpaquePointer?, UInt64, UInt32, UInt32, UInt32, UInt32, UInt32,
                                          Double, Double, Double, Double, Double, UInt32, UInt32, UInt32) -> OpaquePointer?
typealias MakeFinger = @convention(c) (OpaquePointer?, UInt64, UInt32, UInt32, UInt32,
                                       Double, Double, Double, Double, Double, UInt32, UInt32, UInt32) -> OpaquePointer?
typealias Append = @convention(c) (OpaquePointer, OpaquePointer, UInt32) -> Void
typealias FromEvent = @convention(c) (OpaquePointer) -> Message?
typealias FromKey = @convention(c) (UInt32, UInt32) -> Message?

let ioKit = dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", RTLD_NOW | RTLD_GLOBAL)
let makeDigitizer: MakeDigitizer = symbol("IOHIDEventCreateDigitizerEvent", in: ioKit)
let makeFinger: MakeFinger = symbol("IOHIDEventCreateDigitizerFingerEvent", in: ioKit)
let append: Append = symbol("IOHIDEventAppendEvent", in: ioKit)
let fromEvent: FromEvent = symbol("IndigoHIDMessageForTrackpadEventFromHIDEventRef", in: simulatorKit)
let fromKey: FromKey = symbol("IndigoHIDMessageForKeyboardArbitrary", in: simulatorKit)

let makeInput: () -> NSObject = {
    guard let type = NSClassFromString("_TtC12SimulatorKit24SimDeviceLegacyHIDClient"), let meta = object_getClass(type),
          let alloc = class_getMethodImplementation(meta, NSSelectorFromString("alloc")) else { fail("this Xcode has no way to touch the phone") }
    typealias Alloc = @convention(c) (AnyClass, Selector) -> AnyObject
    guard let empty = unsafeBitCast(alloc, to: Alloc.self)(type, NSSelectorFromString("alloc")) as? NSObject else { fail("no input client") }
    let name = NSSelectorFromString("initWithDevice:error:")
    guard let code = class_getMethodImplementation(Swift.type(of: empty), name) else { fail("no input client") }
    typealias Init = @convention(c) (NSObject, Selector, NSObject, AutoreleasingUnsafeMutablePointer<NSError?>) -> NSObject?
    var error: NSError?
    guard let made = unsafeBitCast(code, to: Init.self)(empty, name, phone, &error) else {
        fail("no input client: \(error?.localizedDescription ?? "no reason")")
    }
    return made
}

/// Made by the first order that needs it, `connect`: before iOS is ready nobody listens at the other end.
var ownGive: ((Message?) -> Void)?

func give(_ message: Message?) {
    if ownGive == nil { ownGive = makeGive() }
    ownGive?(message)
}

let makeGive: () -> (Message?) -> Void = {
    let input = makeInput()
    let name = NSSelectorFromString("sendWithMessage:freeWhenDone:completionQueue:completion:")
    guard input.responds(to: name), let code = class_getMethodImplementation(type(of: input), name)
    else { fail("this Xcode takes no touches in this way") }
    typealias Call = @convention(c) (NSObject, Selector, Message, Bool, AnyObject?, AnyObject?) -> Void
    let call = unsafeBitCast(code, to: Call.self)
    return { message in if let message = message { call(input, name, message, true, nil, nil) } }
}

struct Place {
    var x: Double
    var y: Double
}

// What the parts of a touch mean: 1 = near the glass, 2 = on it, 4 = the place, 0x80 = cancelled.
let onGlass: UInt32 = 0x07
let lifted: UInt32 = 0x06
let cancelled: UInt32 = 0x83

/// The bits with which a finger says that it came in over the left or the right side of the glass. They go into the event mask,
/// beside the usual ones (idb, Indigo.h). iOS does not work this out from the place: without them an app's drawer at its edge
/// stays shut. Ask once, when the finger goes down, and give the answer with each message of this finger until it is lifted.
/// 0 is for all other fingers. At the top and at the bottom that is always so in a phone with one app, also in the corners: there iOS
/// would take the finger for itself, at the bottom for the home screen. In a whole phone it shall.
/// The place is the one on the glass that stands upright, from 0 to 1; the glass is that of an iPhone 17, in points.
func edge(_ place: Place, wide: Double = 402, high: Double = 874) -> UInt32 {
    let rim = 10.0 // points: as far as a tap may slip (edge.go)
    let across = place.x * wide, down = place.y * high
    guard down > rim else { return whole ? 0x0204_0000 : 0 } // from the top downwards
    guard high - down > rim else { return whole ? 0x0104_0000 : 0 } // from the bottom upwards
    if across <= rim { return 0x0804_0000 } // from the left side to the right
    if wide - across <= rim { return 0x0404_0000 } // from the right side to the left
    return 0
}

/// One finger, or two of one hand. Without the mark 0x32 in each part of the message the phone does not take
/// it for its own glass.
func touch(_ places: [Place], _ mask: UInt32, from edge: UInt32 = 0) {
    let now = mach_absolute_time()
    let contact: UInt32 = mask == onGlass ? 1 : 0
    let middle = Place(x: places.map { $0.x }.reduce(0, +) / Double(places.count), y: places.map { $0.y }.reduce(0, +) / Double(places.count))
    let hand = places.count > 1
    guard let whole = makeDigitizer(nil, now, hand ? 3 : 2, 0, hand ? 2 : 1, mask, 0, middle.x, middle.y, 0, 0, 0, contact, contact, 0) else { return }
    for (i, place) in places.enumerated() {
        let index = UInt32(hand ? i : 1)
        let identity = UInt32(hand ? i + 2 : 1)
        guard let finger = makeFinger(nil, now, index, identity, mask, place.x, place.y, 0, 0, 0, contact, contact, 0) else { return }
        append(whole, finger, 0)
    }
    guard let message = fromEvent(whole) else {
        note("no message for a touch")
        return
    }
    let size = malloc_size(message)
    for part in 0...places.count {
        let at = 0xa0 * part
        guard size >= at + 0x70 else { break }
        message.storeBytes(of: UInt32(0x32), toByteOffset: at + 0x6c, as: UInt32.self)
        if edge != 0 { message.storeBytes(of: mask | edge, toByteOffset: at + 0x38, as: UInt32.self) }
    }
    give(message)
}

/// Whether the phone is his who sees it. The queue `hands` has it.
var whole = false

/// Home, as the key that an iPhone had once: iOS still takes it (idb, Indigo.h: the source, down or up, the phone's own keys).
func home() {
    typealias FromButton = @convention(c) (Int32, Int32, Int32) -> Message?
    guard let found = dlsym(simulatorKit, "IndigoHIDMessageForButton") else { return note("this Xcode has no key for the home screen") }
    let fromButton = unsafeBitCast(found, to: FromButton.self)
    for phase: Int32 in [1, 2] {
        guard let message = fromButton(0, phase, 0x33) else { return note("no message for the key of the home screen") }
        give(message)
        if phase == 1 { Thread.sleep(forTimeInterval: 0.08) }
    }
}

/// Where the fingers are; the queue `hands` has them.
var fingers: [Int: Place] = [:]
var turnedWide = false
/// The mark of the one finger that is down; two fingers have none.
var cameFrom: UInt32 = 0

func finger(_ phase: Substring, _ id: Int, _ shown: Place) {
    let at = turnedWide ? Place(x: shown.y, y: 1 - shown.x) : shown
    switch phase {
    case "down":
        guard fingers[id] == nil else { return }
        if fingers.isEmpty {
            fingers[id] = at
            cameFrom = edge(at)
            touch([at], onGlass, from: cameFrom)
        } else {
            // A second one makes a hand of them. The app must not take the first one for a tap.
            if let first = fingers.values.first { touch([first], cancelled, from: cameFrom) }
            cameFrom = 0
            fingers[id] = at
            touch([fingers[0], fingers[1]].compactMap { $0 }, onGlass)
        }
    case "move":
        guard fingers[id] != nil else { return }
        fingers[id] = at
        touch([fingers[0], fingers[1]].compactMap { $0 }, onGlass, from: cameFrom)
    default:
        guard fingers[id] != nil else { return }
        fingers[id] = at
        // A hand is lifted as a whole; the finger that stays is no new touch.
        touch([fingers[0], fingers[1]].compactMap { $0 }, lifted, from: cameFrom)
        fingers = [:]
    }
}

func press(_ usage: UInt32, _ bits: UInt32) {
    let held = (0..<8).filter { bits & (1 << $0) != 0 }.map { 0xe0 + UInt32($0) }
    for key in held { give(fromKey(key, 1)) }
    give(fromKey(usage, 1))
    give(fromKey(usage, 2))
    for key in held.reversed() { give(fromKey(key, 2)) }
}

/// Turns the phone: an old message of the window server, to a port of the phone.
func turn(_ wide: Bool) {
    let name = NSSelectorFromString("lookup:error:")
    guard phone.responds(to: name), let code = class_getMethodImplementation(type(of: phone), name)
    else { return note("this Xcode has no way to turn the phone") }
    typealias Call = @convention(c) (NSObject, Selector, AnyObject, AutoreleasingUnsafeMutablePointer<NSError?>) -> UInt32
    var error: NSError?
    let port = unsafeBitCast(code, to: Call.self)(phone, name, "PurpleWorkspacePort" as NSString, &error)
    guard port != 0 else { return note("the phone cannot be turned: no port") }
    var message = [UInt32](repeating: 0, count: 28)
    message[0] = 0x13 // a copy of the right to send
    message[1] = 108
    message[2] = port
    message[5] = 0x7b
    message[6] = 50 | 0x20000 // the orientation has changed, said by the host
    message[18] = 4
    message[19] = wide ? 4 : 1
    let status = message.withUnsafeMutableBytes { bytes -> kern_return_t in
        guard let start = bytes.baseAddress else { return KERN_INVALID_ADDRESS }
        return mach_msg(start.assumingMemoryBound(to: mach_msg_header_t.self), MACH_SEND_MSG | MACH_SEND_TIMEOUT, 108, 0,
                        mach_port_t(MACH_PORT_NULL), 1000, mach_port_t(MACH_PORT_NULL))
    }
    guard status == KERN_SUCCESS else { return note("the phone cannot be turned: \(status)") }
    turnedWide = wide
    fingers = [:]
    work.async {
        landscape = wide
        keyWanted = true
        look()
    }
}

/// The keys come from a keyboard at a cable. Without the cable iOS takes them too, but forgets the ones that are
/// held: every letter is small then, and Cmd+V is a "v".
func connect() {
    give(nil)
    let name = NSSelectorFromString("setHardwareKeyboardEnabled:keyboardType:error:")
    guard phone.responds(to: name), let code = class_getMethodImplementation(type(of: phone), name)
    else { return note("this Xcode has no way to change the keyboard") }
    typealias Call = @convention(c) (NSObject, Selector, Bool, Int, AutoreleasingUnsafeMutablePointer<NSError?>) -> Bool
    var error: NSError?
    if !unsafeBitCast(code, to: Call.self)(phone, name, true, 0, &error) { note("the keyboard has no cable, so capital letters will be small") }
}

// MARK: - What comes in

func order(_ line: Substring) {
    let w = line.split(separator: " ")
    guard let first = w.first else { return }
    switch (first, w.count) {
    case ("touch", 5):
        guard let id = Int(w[2]), id == 0 || id == 1, let x = Double(w[3]), let y = Double(w[4]) else { break }
        return hands.async { finger(w[1], id, Place(x: min(1, max(0, x)), y: min(1, max(0, y)))) }
    case ("press", 3):
        guard let usage = UInt32(w[1]), let bits = UInt32(w[2]) else { break }
        return hands.async { press(usage, bits) }
    case ("turn", 2):
        return hands.async { turn(w[1] == "landscape") }
    case ("connect", 1):
        return hands.async { connect() }
    case ("whole", 1):
        return hands.async { whole = true }
    case ("home", 1):
        return hands.async { home() }
    case ("show", 1):
        return work.async { shown = true; keyWanted = true; look() }
    case ("keyframe", 1):
        return work.async { keyWanted = true; look() }
    case ("kbps", 2):
        guard let n = Int(w[1]), n > 0 else { break }
        return work.async { kbps = n; encoder?.rate(n) }
    case ("codec", 2):
        return work.async { asJPEG = w[1] == "jpeg"; keyWanted = true; look() }
    default:
        break
    }
    note("an order that is not understood: \(first)")
}

step("screen and touches")
// Whoever hears "ready" knows already whether something is on the glass.
work.sync { findSurface(); sayDark() }
step("first picture tried")
note("seconds until: " + steps.joined(separator: ", "))
tick.resume()
send(3, 0, Data("{\"ready\":true}".utf8))
while let line = readLine() { order(line[...]) }
exit(0)
