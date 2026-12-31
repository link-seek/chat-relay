package im

// Capabilities describes what a provider can do. The bridge must branch on these
// flags instead of assuming Feishu semantics (topics, group files, editable cards).
type Capabilities struct {
	// Threads means every message has a thread id that can be addressed.
	Threads bool
	// Cards means the provider can render the neutral Card model.
	Cards bool
	// EditableCards means an already sent card can be patched in place.
	EditableCards bool
	// GroupInboundFiles means files/images sent in a group reach the handler.
	GroupInboundFiles bool
	// OutboundFiles means artifacts can be sent to a group or direct chat.
	OutboundFiles bool
	// Streaming means the provider has a native streaming-message primitive.
	Streaming bool
	// MaxTextBytes is the per-message text limit. Adapters split larger text.
	MaxTextBytes int
}
