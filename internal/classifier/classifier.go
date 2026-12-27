package classifier

import (
	"context"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

type Input struct{ Title, Description string }
type Result struct {
	Categories []record.Category
	Classifier record.Classification
}
type Classifier interface {
	Classify(context.Context, Input) (Result, error)
}
type Noop struct{}

func (Noop) Classify(ctx context.Context, _ Input) (Result, error) {
	return Result{Classifier: record.Classification{Model: "none"}}, ctx.Err()
}
