package server

// "Because now it raises a false alarm / To something else / While a real thing is happening"
//
// 「[Opus 5.5] ciWatchSubsystem is the ci.watch built-in and its re-arm, which reads every namespace」
// 「[Opus 5.5] the node knows. It was a step of embedding, so its time was said as embedding's.」
type ciWatchSubsystem struct{}

func (ciWatchSubsystem) Name() string { return "ci-watch" }

func (ciWatchSubsystem) Init(s *QNTXServer) error {
	s.setupCIWatch()
	return nil
}
