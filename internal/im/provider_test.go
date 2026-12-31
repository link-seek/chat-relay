package im

import (
	"context"
	"testing"
)

type fakeProvider struct{ caps Capabilities }

func (f fakeProvider) Name() string                              { return "fake" }
func (f fakeProvider) Start(context.Context, EventHandler) error { return nil }
func (f fakeProvider) Sender() Sender                            { return nil }
func (f fakeProvider) Files() FileDownloader                     { return nil }
func (f fakeProvider) Cards() CardBuilder                        { return nil }
func (f fakeProvider) Capabilities() Capabilities                { return f.caps }

func TestProviderContractCompiles(t *testing.T) {
	var _ Provider = fakeProvider{caps: Capabilities{Threads: true, Cards: true, MaxTextBytes: 60000}}
}
