import PhotosUI
import SwiftUI

/// Pictures for a message, in the keyboard's place: the system's own picker,
/// which asks for no permission, with the chat and its composer over it.
struct SimplePhotos: View {
    @Binding var items: [PhotosPickerItem]
    @State private var picked: [PhotosPickerItem] = []
    @Environment(\.dismiss) private var dismiss

    static let height: CGFloat = 400
    /// How far the composer goes up for it, from its place over the tabs.
    static let lift: CGFloat = height - 62

    var body: some View {
        PhotosPicker(selection: $picked, maxSelectionCount: 4, selectionBehavior: .continuous, matching: .any(of: [.images, .videos])) { EmptyView() }
            .photosPickerStyle(.inline)
            .photosPickerAccessoryVisibility(.hidden, edges: .all)
            .ignoresSafeArea()
            .overlay(alignment: .topLeading) {
                SimpleGlassButton(title: "Close", icon: .x, size: 44) { dismiss() }.padding(16)
            }
            .overlay(alignment: .bottom) {
                if !picked.isEmpty {
                    SimpleWideButton(title: "Attach \(picked.count)", icon: .plus) {
                        items = picked
                        dismiss()
                    }
                    .fixedSize()
                    .transition(.scale(scale: 0.6).combined(with: .opacity))
                }
            }
            .animation(Motion.snappy, value: picked.isEmpty)
            .presentationDetents([.height(Self.height), .large])
            .presentationDragIndicator(.visible)
            .presentationBackgroundInteraction(.enabled(upThrough: .height(Self.height)))
    }
}
