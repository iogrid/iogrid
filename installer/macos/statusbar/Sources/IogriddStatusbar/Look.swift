// The colours of the iPhone app (mobile/iphone/Common/Theme.swift, "Deep ocean"): deep blue, and warm lights as those of
// a town. For a Mac in its light appearance the same two on a day's sky.

import SwiftUI

struct Look {
    /// night: the ground; dusk: light on the ground; sun: what one clicks; lamp: the lights of the places and the way to
    /// them; ice: the land.
    let night, dusk, sun, sunLight, onSun, lamp, lampLight, ice, ink, soft, trouble, veil, spark, earthNear, earthFar: Color
    private let from, to: SIMD3<Double>

    private init(night: Int, dusk: Int, sun: Int, sunLight: Int, onSun: Int, lamp: Int, lampLight: Int, ice: Int, ink: Int, soft: Int,
                 trouble: Int, veil: Int, spark: Int, earthNear: Int, earthFar: Int) {
        (self.night, self.dusk, self.sun, self.sunLight, self.onSun) = (Color(hex: night), Color(hex: dusk), Color(hex: sun), Color(hex: sunLight), Color(hex: onSun))
        (self.lamp, self.lampLight, self.ice, self.ink, self.soft) = (Color(hex: lamp), Color(hex: lampLight), Color(hex: ice), Color(hex: ink), Color(hex: soft))
        (self.trouble, self.veil, self.spark, self.earthNear, self.earthFar) = (Color(hex: trouble), Color(hex: veil), Color(hex: spark), Color(hex: earthNear), Color(hex: earthFar))
        (from, to) = (parts(ice), parts(sun))
    }

    static let dark = Look(night: 0x050A1C, dusk: 0x14357F, sun: 0x38B6FF, sunLight: 0xA9E2FF, onSun: 0x04102B, lamp: 0xF3A52A, lampLight: 0xFFCF7B,
                           ice: 0x6C8FDC, ink: 0xEEF3FF, soft: 0xA8B6D4, trouble: 0xFFA396, veil: 0xFFFFFF, spark: 0xFFFFFF, earthNear: 0x10265A, earthFar: 0x060E24)
    static let light = Look(night: 0xF1F6FE, dusk: 0xB9D3F8, sun: 0x0B63C8, sunLight: 0x2F8DF0, onSun: 0xFFFFFF, lamp: 0xE58A00, lampLight: 0xF09A10,
                            ice: 0x3F6CC0, ink: 0x0A1738, soft: 0x4A5A7E, trouble: 0xB3261E, veil: 0x0A1738, spark: 0x0A1738, earthNear: 0xFCFDFF, earthFar: 0xBDD4F5)

    static func of(_ scheme: ColorScheme) -> Look { scheme == .dark ? dark : light }

    /// From ice (0) to sun (1).
    func glow(_ t: Double) -> Color {
        let c = from + (to - from) * t
        return Color(red: c.x, green: c.y, blue: c.z)
    }
}

private func parts(_ hex: Int) -> SIMD3<Double> { SIMD3(Double(hex >> 16 & 255), Double(hex >> 8 & 255), Double(hex & 255)) / 255 }

extension Color {
    init(hex: Int) {
        let c = parts(hex)
        self.init(red: c.x, green: c.y, blue: c.z)
    }
}

/// What one does next on a page.
struct BigButton: ButtonStyle {
    let look: Look
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 14, weight: .semibold)).foregroundStyle(isEnabled ? look.onSun : look.soft)
            .frame(maxWidth: .infinity).frame(height: 38)
            .background(isEnabled ? look.sun : look.veil.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
            .opacity(configuration.isPressed ? 0.8 : 1)
            .contentShape(RoundedRectangle(cornerRadius: 10))
    }
}

/// The one large switch.
struct LargeSwitch: ToggleStyle {
    let look: Look
    /// It is on the way: neither on nor off.
    let isGoing: Bool

    func makeBody(configuration: Configuration) -> some View {
        let isOn = configuration.isOn
        return Button { configuration.isOn.toggle() } label: {
            ZStack(alignment: isOn ? .trailing : .leading) {
                Capsule()
                    .fill(isOn ? AnyShapeStyle(LinearGradient(colors: [look.sunLight, look.sun], startPoint: .top, endPoint: .bottom)) : AnyShapeStyle(look.veil.opacity(0.16)))
                    .opacity(isGoing ? 0.55 : 1)
                    .overlay(Capsule().strokeBorder(look.veil.opacity(isOn ? 0 : 0.22)))
                Circle()
                    .fill(.white)
                    .overlay { if isGoing { Spinner(color: look.sun) } }
                    .shadow(color: .black.opacity(0.28), radius: 3, y: 1)
                    .padding(4)
            }
            .frame(width: 96, height: 52)
            .shadow(color: isOn ? look.sun.opacity(0.4) : .clear, radius: 14, y: 4)
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .animation(.spring(response: 0.3, dampingFraction: 0.8), value: isOn)
        .accessibilityRepresentation { Toggle(isOn: configuration.$isOn) { configuration.label } }
    }
}

private struct Spinner: View {
    let color: Color
    @State private var turn = 0.0

    var body: some View {
        Circle()
            .trim(from: 0.05, to: 0.72)
            .stroke(color, style: StrokeStyle(lineWidth: 3, lineCap: .round))
            .padding(12)
            .rotationEffect(.degrees(turn))
            .onAppear { withAnimation(.linear(duration: 0.9).repeatForever(autoreverses: false)) { turn = 360 } }
    }
}

/// A list that begins under the title bar. One that touches the bar gets a grey band of macOS behind it.
struct UnderTitle: ViewModifier {
    func body(content: Content) -> some View {
        VStack(spacing: 0) {
            Color.clear.frame(height: 1)
            content
        }
    }
}
