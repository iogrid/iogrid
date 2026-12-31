import SwiftUI

/// Night and sun, as on iogrid.org (docs/design-system.md): the ground is night, and light is where something runs.
extension Color {
    static let night = Color(red: 0.020, green: 0.047, blue: 0.059)
    static let dusk = Color(red: 0.043, green: 0.231, blue: 0.278)
    static let sun = Color(red: 0.953, green: 0.647, blue: 0.165)
    static let sunLight = Color(red: 1, green: 0.812, blue: 0.482)
    static let ice = Color(red: 0.498, green: 0.839, blue: 0.898)
    static let ink = Color(red: 0.929, green: 0.961, blue: 0.965)
    static let soft = Color(red: 0.663, green: 0.741, blue: 0.761)
    static let trouble = Color(red: 1, green: 0.639, blue: 0.588)

    /// From ice (0) to sun (1).
    static func glow(_ t: Double) -> Color {
        Color(red: 0.498 + 0.455 * t, green: 0.839 - 0.192 * t, blue: 0.898 - 0.733 * t)
    }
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
                .overlay(RoundedRectangle(cornerRadius: radius).strokeBorder(.white.opacity(0.1)))
        }
    }

    @ViewBuilder
    func bead(tint: Color? = nil) -> some View {
        if #available(iOS 26, *) {
            glassEffect(tint.map { .regular.tint($0).interactive() } ?? .regular.interactive(), in: .capsule)
        } else {
            background(tint.map(AnyShapeStyle.init) ?? AnyShapeStyle(.ultraThinMaterial), in: .capsule)
                .overlay(Capsule().strokeBorder(.white.opacity(0.1)))
        }
    }
}

/// The one button that decides.
struct MainButton: ButtonStyle {
    var isQuiet = false

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.title3.weight(.semibold))
            .foregroundStyle(isQuiet ? Color.ink : Color.night)
            .frame(maxWidth: .infinity, minHeight: 60)
            .background {
                Capsule().fill(isQuiet ? AnyShapeStyle(.white.opacity(0.1)) : AnyShapeStyle(
                    LinearGradient(colors: [.sunLight, .sun], startPoint: .top, endPoint: .bottom)))
            }
            .overlay { if isQuiet { Capsule().strokeBorder(.white.opacity(0.14)) } }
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
