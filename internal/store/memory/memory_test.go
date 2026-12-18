package memory_test

import (
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
	"github.com/lapierrejl/rex-agents/internal/store/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(_ *testing.T, r core.Rules) storetest.Stores {
		return storetest.Stores{Mail: memory.NewMail(), Queue: memory.NewQueue(r), Marks: memory.NewMarks(), Outbox: memory.NewOutbox(r), WatcherInfo: memory.NewWatcherInfo()}
	})
}
