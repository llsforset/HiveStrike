package firewall

import "testing"

// A range may hand an address to one challenge, take it back when the
// challenge's target is closed, and give the same address to another
// challenge later. So the addresses of a challenge are kept together, under
// the challenge, and are replaced as a whole.

func TestChallengeHostsAreSetReplacedAndTakenBack(t *testing.T) {
	scope, err := NewScope(nil, nil)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	scope.SetChallengeHosts("c1", []string{"10.0.0.5", "10.0.0.6"})
	if !scope.Allows("10.0.0.5", nil) || !scope.Allows("10.0.0.6", nil) {
		t.Fatal("the addresses of a started challenge must be reachable")
	}
	// The target is closed and started again: the address is the range's to
	// give to someone else.
	scope.SetChallengeHosts("c1", []string{"10.0.0.9"})
	if scope.Allows("10.0.0.5", nil) || scope.Allows("10.0.0.6", nil) {
		t.Fatal("an address that was taken back must not be reachable")
	}
	if !scope.Allows("10.0.0.9", nil) {
		t.Fatal("the new address must be reachable")
	}
	scope.SetChallengeHosts("c1", nil)
	if scope.Allows("10.0.0.9", nil) {
		t.Fatal("a closed challenge has no reachable address")
	}
}

// Taking back the addresses of one challenge leaves every other challenge's
// where it was.
func TestTakingBackOneChallengeLeavesTheOthers(t *testing.T) {
	scope, _ := NewScope(nil, nil)
	scope.SetChallengeHosts("c1", []string{"10.0.0.5"})
	scope.SetChallengeHosts("c2", []string{"10.0.0.6"})
	scope.SetChallengeHosts("c1", nil)
	if !scope.Allows("10.0.0.6", nil) {
		t.Fatal("the other challenge's address must stay reachable")
	}
}

// An address that moved from one challenge to another is reachable for its
// new challenge, and nothing else about it changed.
func TestAnAddressMovesToAnotherChallenge(t *testing.T) {
	scope, _ := NewScope(nil, nil)
	scope.SetChallengeHosts("c1", []string{"10.0.0.5"})
	scope.SetChallengeHosts("c1", nil)
	scope.SetChallengeHosts("c2", []string{"10.0.0.5"})
	if !scope.Allows("10.0.0.5", nil) {
		t.Fatal("the address must be reachable again for the challenge that holds it now")
	}
	scope.SetChallengeHosts("c2", nil)
	if scope.Allows("10.0.0.5", nil) {
		t.Fatal("and closed with that challenge")
	}
}

// A challenge's addresses never open a way around a denial: the platform and
// the model endpoints stay closed.
func TestChallengeHostsDoNotUndoADenial(t *testing.T) {
	scope, _ := NewScope(nil, nil)
	scope.DenyHosts([]string{"169.254.169.254"})
	scope.SetChallengeHosts("c1", []string{"169.254.169.254"})
	if scope.Allows("169.254.169.254", nil) {
		t.Fatal("a denied host stays denied")
	}
}
