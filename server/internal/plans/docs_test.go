// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"testing"

	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/overlap"
)

// Lexical doc vectors share the vector(768) column type with every other
// embedding. overlap cannot import intents, so the two constants meet here.
func TestLexicalDocVectorsFitTheColumn(t *testing.T) {
	if overlap.LexicalDimensions != intents.Dimensions {
		t.Fatalf("overlap.LexicalDimensions = %d, intents.Dimensions = %d", overlap.LexicalDimensions, intents.Dimensions)
	}
}
