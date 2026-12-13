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

// otherDaemonMessage is the one explanation every surface uses.
func otherDaemonMessage() string {
	return fmt.Sprintf("another idea-harness daemon is answering on %s, but not with this state directory's token "+
		"(it was probably started with a different IDEA_HARNESS_STATE). It is healthy, so leave it alone: "+
		"use the state directory it was started with, or set IDEA_HARNESS_ADDR to a free address (e.g. 127.0.0.1:8788) for this one",
		daemonAddr())
}
