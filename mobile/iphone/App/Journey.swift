import ActivityKit
import Foundation

/// Shows the way to a place in the Dynamic Island, for somebody who leaves the app at once.
@MainActor
enum Journey {
    private static var current: Activity<Trip>?

    static func begin(to place: Place) {
        let state = content(.init(place: place.id))
        if let current { return Task { await current.update(state) }.forget() }
        current = try? Activity.request(attributes: Trip(), content: state)
    }

    static func arrive(at place: Place) { end(.init(place: place.id, isThere: true), after: 5) }

    static func fail(at place: Place, _ problem: Problem) { end(.init(place: place.id, trouble: problem.title), after: 8) }

    static func stop() { end(nil, after: 0) }

    private static func end(_ state: Trip.ContentState?, after seconds: Double) {
        guard let activity = current else { return }
        current = nil
        Task {
            if let state {
                await activity.update(content(state))
                try? await Task.sleep(for: .seconds(seconds))
            }
            await activity.end(nil, dismissalPolicy: .immediate)
        }
    }

    private static func content(_ state: Trip.ContentState) -> ActivityContent<Trip.ContentState> {
        ActivityContent(state: state, staleDate: .now.addingTimeInterval(45))
    }
}

private extension Task {
    func forget() {}
}
