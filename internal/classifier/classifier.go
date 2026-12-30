// Package classifierは、ページを分類の一覧（taxonomy）に振り分ける。
// 呼ぶのはクロールする側だけで、索引への投入や検索では呼ばない。
package classifier

import (
	"context"

	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// Inputは分類の手がかり。Textは本文の冒頭で、分類にだけ使い、保存しない。
type Input struct{ URL, Title, Description, Text string }
type Result struct {
	Categories []record.Category
	Classifier record.Classification
	// Harmfulは、違法、性的、詐欺、個人情報を晒すなど、配るべきでないと判定したこと。
	Harmful bool
	// Uselessは、ログイン画面やエラー画面など、検索結果として役に立たないと判定したこと。
	Useless bool
}
type Classifier interface {
	Classify(context.Context, Input) (Result, error)
}
type Noop struct{}

func (Noop) Classify(ctx context.Context, _ Input) (Result, error) {
	return Result{Classifier: record.Classification{Model: "none"}}, ctx.Err()
}
