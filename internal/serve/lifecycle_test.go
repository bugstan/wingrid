package serve

import (
	"errors"
	"testing"
)

func TestQuitRejectsStartingInstance(t *testing.T) {
	var l lifecycle
	if err := l.beginStart(); err != nil {
		t.Fatal(err)
	}
	if err := l.beginQuit(false, func() error { return nil }); err == nil {
		t.Fatal("the quit check must not pass while a start is unfinished")
	}
	l.endStart()
	if err := l.beginQuit(false, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := l.beginStart(); err == nil {
		t.Fatal("no start is allowed once the quit check has passed")
	}
}

func TestQuitCheckAndStartAreAtomic(t *testing.T) {
	var l lifecycle
	checking, release := make(chan struct{}), make(chan struct{})
	quitResult, startResult := make(chan error, 1), make(chan error, 1)
	go func() {
		quitResult <- l.beginQuit(false, func() error {
			close(checking)
			<-release
			return nil
		})
	}()
	<-checking
	go func() { startResult <- l.beginStart() }()
	close(release)
	if err := <-quitResult; err != nil {
		t.Fatal(err)
	}
	if err := <-startResult; err == nil {
		t.Fatal("a start that arrives during the quit check should be refused")
	}
}

func TestRejectedQuitAllowsStart(t *testing.T) {
	var l lifecycle
	busy := errors.New("instances running")
	if err := l.beginQuit(false, func() error { return busy }); err != busy {
		t.Fatal(err)
	}
	if err := l.beginStart(); err != nil {
		t.Fatal(err)
	}
	l.endStart()
}
