package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func uiTester(t *testing.T, view func()) *ui.Tester {
	return ui.NewTester(view, 1060, 900)
}
