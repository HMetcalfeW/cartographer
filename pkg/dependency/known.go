package dependency

import (
	"bytes"
	_ "embed"
	"fmt"
	"sync"
)

var (
	//go:embed known.yaml
	knownYAML []byte

	// knownRules are the references of popular custom kinds, which need no refs
	// file. They are not part of Options.Rules, so that a cluster read neither
	// asks for their kinds nor reports them as unread.
	knownRules = sync.OnceValue(func() []Rule {
		rules, err := LoadRules(bytes.NewReader(knownYAML))
		if err != nil {
			panic(fmt.Sprintf("known.yaml: %v", err))
		}
		return rules
	})
)
