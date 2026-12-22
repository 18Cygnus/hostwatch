package agentapi

func (a *API) HoldDecodeSlots(n int) (release func()) {
	for range n {
		a.decoding <- struct{}{}
	}
	return func() {
		for range n {
			<-a.decoding
		}
	}
}
