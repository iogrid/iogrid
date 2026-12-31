import SwiftUI

/// One set of colours. night: the ground; dusk: light on the ground; sun: what one taps; lamp: the lights
/// of the places and the way to them; ice: the land.
struct Look {
    let name: String
    let night, dusk, sun, sunLight, onSun, lamp, lampLight, ice, ink, soft, trouble, veil, spark, earthNear, earthFar: Color
    var isLight = false

    init(_ name: String, night: Int, dusk: Int, sun: Int, sunLight: Int, onSun: Int, ice: Int, ink: Int, soft: Int, earth: (Int, Int),
         lamp: (Int, Int)? = nil, trouble: Int = 0xFFA396, veil: Int = 0xFFFFFF, spark: Int = 0xFFFFFF, isLight: Bool = false) {
        self.name = name
        (self.night, self.dusk, self.sun, self.sunLight, self.onSun) = (Color(hex: night), Color(hex: dusk), Color(hex: sun), Color(hex: sunLight), Color(hex: onSun))
        (self.ice, self.ink, self.soft, self.trouble) = (Color(hex: ice), Color(hex: ink), Color(hex: soft), Color(hex: trouble))
        (self.veil, self.spark, earthNear, earthFar) = (Color(hex: veil), Color(hex: spark), Color(hex: earth.0), Color(hex: earth.1))
        (self.lamp, lampLight) = (Color(hex: lamp?.0 ?? sun), Color(hex: lamp?.1 ?? sunLight))
        self.isLight = isLight
        (from, to) = (Self.parts(ice), Self.parts(sun))
    }

    private let from, to: SIMD3<Double>
    private static func parts(_ hex: Int) -> SIMD3<Double> { SIMD3(Double(hex >> 16 & 255), Double(hex >> 8 & 255), Double(hex & 255)) / 255 }

    /// From ice (0) to sun (1).
    func glow(_ t: Double) -> Color {
        let c = from + (to - from) * t
        return Color(red: c.x, green: c.y, blue: c.z)
    }

    /// The first one is what the app looks like until somebody chooses. The widget and the icon always have it.
    static let all = [
        Look(String(localized: "Deep ocean"), night: 0x050A1C, dusk: 0x14357F, sun: 0x38B6FF, sunLight: 0xA9E2FF, onSun: 0x04102B, ice: 0x6C8FDC, ink: 0xEEF3FF, soft: 0xA8B6D4, earth: (0x10265A, 0x060E24),
             lamp: (0xF3A52A, 0xFFCF7B)) /* warm, as the lights of a town are */,
        Look(String(localized: "Northern light"), night: 0x04100C, dusk: 0x0C4A35, sun: 0x2BD98A, sunLight: 0xA2F7CB, onSun: 0x03150D, ice: 0x62B093, ink: 0xECF8F2, soft: 0xA5C0B4, earth: (0x0C3024, 0x05140F)),
        Look(String(localized: "Violet evening"), night: 0x0C0720, dusk: 0x43218A, sun: 0xF062CF, sunLight: 0xFFB3EA, onSun: 0x21041B, ice: 0x9583F0, ink: 0xF5F0FF, soft: 0xBAAFD8, earth: (0x281456, 0x0F0828)),
        Look(String(localized: "Black and white"), night: 0x000000, dusk: 0x26262A, sun: 0xF0F0F2, sunLight: 0xFFFFFF, onSun: 0x000000, ice: 0x8E8E96, ink: 0xFFFFFF, soft: 0xA6A6AD, earth: (0x1B1B1E, 0x070708)),
        Look(String(localized: "Daylight"), night: 0xE6EFF2, dusk: 0xB4D8E2, sun: 0x0A7F5A, sunLight: 0x11986C, onSun: 0xFFFFFF, ice: 0x2A6C7E, ink: 0x0B1F26, soft: 0x4A626B, earth: (0xFAFDFE, 0xC4DCE4),
             trouble: 0xB3261E, veil: 0x0B1F26, spark: 0x0B1F26, isLight: true),
        Look(String(localized: "Night and sun"), night: 0x050C0F, dusk: 0x0B3B47, sun: 0xF3A52A, sunLight: 0xFFCF7B, onSun: 0x050C0F, ice: 0x7FD6E5, ink: 0xEDF5F6, soft: 0xA9BDC2, earth: (0x0D2B36, 0x050F14)),
    ]
    private(set) static var index = min(all.count - 1, max(0, UserDefaults.standard.integer(forKey: "look")))
    static var now: Look { all[index] }
    static func choose(_ i: Int) {
        index = i
        UserDefaults.standard.set(i, forKey: "look")
    }
}

extension Color {
    init(hex: Int) { self.init(red: Double(hex >> 16 & 255) / 255, green: Double(hex >> 8 & 255) / 255, blue: Double(hex & 255) / 255) }

    static var night: Color { Look.now.night }
    static var dusk: Color { Look.now.dusk }
    static var sun: Color { Look.now.sun }
    static var sunLight: Color { Look.now.sunLight }
    static var onSun: Color { Look.now.onSun }
    static var lamp: Color { Look.now.lamp }
    static var lampLight: Color { Look.now.lampLight }
    static var ice: Color { Look.now.ice }
    static var ink: Color { Look.now.ink }
    static var soft: Color { Look.now.soft }
    static var trouble: Color { Look.now.trouble }
    static var veil: Color { Look.now.veil }
    static var spark: Color { Look.now.spark }
    static func glow(_ t: Double) -> Color { Look.now.glow(t) }
}

extension ColorScheme {
    static var look: ColorScheme { Look.now.isLight ? .light : .dark }
}

extension Font {
    static func display(_ size: CGFloat, relativeTo style: TextStyle = .largeTitle) -> Font {
        .system(style, design: .default, weight: .bold).width(.expanded)
    }
}

extension View {
    /// A plate of glass above the globe.
    @ViewBuilder
    func plate(_ radius: CGFloat = 32) -> some View {
        if #available(iOS 26, *) {
            glassEffect(.regular.tint(Color.night.opacity(0.35)), in: .rect(cornerRadius: radius))
        } else {
            background(.ultraThinMaterial, in: .rect(cornerRadius: radius))
                .overlay(RoundedRectangle(cornerRadius: radius).strokeBorder(Color.veil.opacity(0.1)))
        }
    }

    @ViewBuilder
    func bead(tint: Color? = nil) -> some View {
        if #available(iOS 26, *) {
            glassEffect(tint.map { .regular.tint($0).interactive() } ?? .regular.interactive(), in: .capsule)
        } else {
            background(tint.map(AnyShapeStyle.init) ?? AnyShapeStyle(.ultraThinMaterial), in: .capsule)
                .overlay(Capsule().strokeBorder(Color.veil.opacity(0.1)))
        }
    }
}

/// The one button that decides.
struct MainButton: ButtonStyle {
    var isQuiet = false

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.title3.weight(.semibold))
            .foregroundStyle(isQuiet ? Color.ink : Color.onSun)
            .frame(maxWidth: .infinity, minHeight: 60)
            .background {
                Capsule().fill(isQuiet ? AnyShapeStyle(Color.veil.opacity(0.1)) : AnyShapeStyle(
                    LinearGradient(colors: [.sunLight, .sun], startPoint: .top, endPoint: .bottom)))
            }
            .overlay { if isQuiet { Capsule().strokeBorder(Color.veil.opacity(0.14)) } }
            .shadow(color: isQuiet ? .clear : .sun.opacity(0.35), radius: 18, y: 6)
            .scaleEffect(configuration.isPressed ? 0.97 : 1)
            .animation(.spring(duration: 0.25), value: configuration.isPressed)
    }
}

/// How fast, as people say it.
func speedText(_ bytes: Double) -> String {
    let bits = bytes * 8
    if bits < 1_000_000 { return "\((bits / 1000).formatted(.number.precision(.fractionLength(0)))) kbit/s" }
    return "\((bits / 1_000_000).formatted(.number.precision(.fractionLength(bits < 100_000_000 ? 1 : 0)))) Mbit/s"
}

/// The free share is 2 GB of 1024 MB each, so everything is counted that way.
func sizeText(_ bytes: UInt64) -> String { Int64(clamping: bytes).formatted(.byteCount(style: .memory)) }

func wayText(_ kilometres: Double) -> String {
    let rounded = (kilometres / 10).rounded() * 10
    return Measurement(value: rounded, unit: UnitLength.kilometers).formatted(.measurement(width: .abbreviated, usage: .road, numberFormatStyle: .number.precision(.fractionLength(0))))
}
