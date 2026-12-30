package rules

import (
	"testing"
	"time"
)

func TestDocumentedValueExample(t *testing.T) {
	c, err := Load("../../../docs/functional/external-temperature.yml", time.UTC, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range c.Outputs() {
		if o.Value == "" {
			t.Errorf("%s is not a value output", o.Name)
		}
	}
}
