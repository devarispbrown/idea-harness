package cli

import "fmt"

// anotherDaemonHolds reports whether something answers the harness health route
// on this address even though this CLI cannot use it. That is the signature of a
// daemon started with a different IDEA_HARNESS_STATE: it is healthy, it holds
// the port, and this state directory has no (or a different) token for it.
//
// Said as "not running" it sends people to start a daemon that cannot bind, and
// said as "stop it" it sends them to kill a healthy daemon that is somebody
// else's -- two different state directories on one address was reported as
// both (config audit P3-15/16).
func anotherDaemonHolds() bool {
	return !healthy() && daemonAnswersHealth()
}

// otherDaemonMessage is the one explanation every surface uses. It claims only
// what is known: something that answers this harness's health route holds the
// address and this state directory has no token for it. Whether it is somebody
// else's or an old daemon of the user's own is not knowable from here.
func otherDaemonMessage() string {
	return fmt.Sprintf("a daemon that was not started from this state directory holds %s. "+
		"If it belongs to another project or state directory, set IDEA_HARNESS_ADDR to a free address "+
		"(e.g. 127.0.0.1:8788) for this one; if it is an old daemon of yours, run `idea daemon stop` with the "+
		"IDEA_HARNESS_STATE it was started with, or stop that one process (%s)",
		daemonAddr(), stopHint())
}
