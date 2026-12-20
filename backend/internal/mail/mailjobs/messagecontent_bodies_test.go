package mailjobs

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/messagecontent"
)

// A run takes another batch while more may be due, until the account
// stops or the run has taken its most.
func TestRunsOn(t *testing.T) {
	more := bodyStep{Batch: messagecontent.Batch{Saved: 20, More: true}}
	// steps returns n batches that each found more due, then last.
	steps := func(n int, last bodyStep) []bodyStep {
		return append(slices.Repeat([]bodyStep{more}, n), last)
	}
	for name, c := range map[string]struct {
		steps []bodyStep
		want  bool
	}{
		"the first batch":      {nil, true},
		"more may be due":      {steps(0, more), true},
		"nothing saved":        {steps(0, bodyStep{Batch: messagecontent.Batch{More: true}}), true},
		"none left":            {steps(0, bodyStep{Batch: messagecontent.Batch{Saved: 3}}), false},
		"the account stopped":  {steps(0, bodyStep{Batch: more.Batch, Stopped: true}), false},
		"one batch left":       {steps(maxBodyBatches-2, more), true},
		"the run's last batch": {steps(maxBodyBatches-1, more), false},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, c.want, runsOn(c.steps)) })
	}
}

// A run's output adds up every batch it took.
func TestBodiesOutput(t *testing.T) {
	steps := []bodyStep{
		{Batch: messagecontent.Batch{Saved: 20, More: true}},
		{Batch: messagecontent.Batch{Saved: 3, Failed: 2}},
	}

	assert.Equal(t, MessageBodiesOutput{Saved: 23, Failed: 2}, bodiesOutput(steps))
}
