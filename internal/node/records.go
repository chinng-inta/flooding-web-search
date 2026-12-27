package node

import (
	"context"
	"errors"
	"log/slog"

	"github.com/chinng-inta/flooding-web-search/internal/record"
)

var ErrNoIndex = errors.New("このピアには索引がありません")

// Changeは索引の変更の結果。変更した後に件数を数えられなければ、Countedがfalseで件数は0になる。
type Change struct {
	Removed, Documents uint64
	Counted            bool
}

// Upsertは稼働中の索引へ追加・上書きし、変更後の件数を返す。
// 停止中の投入と同じIndex.Upsertを通すので、投入時の検証や除外はそこに置けば両方に効く。
func (n *Node) Upsert(ctx context.Context, recs []record.Record) (Change, error) {
	return n.write(ctx, func(ctx context.Context) error { return n.Index.Upsert(ctx, recs) })
}

// Deleteは稼働中の索引から消し、実際に消えた件数と変更後の件数を返す。
func (n *Node) Delete(ctx context.Context, urls []string) (Change, error) {
	return n.write(ctx, func(ctx context.Context) error { return n.Index.Delete(ctx, urls) })
}

// writeは索引の変更を1件ずつ行い、停止処理が終わるのを待てるように数える。
func (n *Node) write(ctx context.Context, change func(context.Context) error) (Change, error) {
	if n.Index == nil {
		return Change{}, ErrNoIndex
	}
	n.mu.Lock()
	if n.stoppingLocked() {
		n.mu.Unlock()
		return Change{}, ErrStopped
	}
	n.writes++
	n.wg.Add(1) // 書き込み中に索引を閉じないよう、Closeでも待つ。
	n.mu.Unlock()
	defer n.wg.Done()
	defer func() {
		n.mu.Lock()
		n.writes--
		n.settleLocked()
		n.mu.Unlock()
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(n.ctx, cancel)()
	select {
	case n.writeSlot <- struct{}{}:
		defer func() { <-n.writeSlot }()
	case <-ctx.Done():
		return Change{}, ctx.Err()
	}
	before, e := n.Index.Stats(ctx)
	if e != nil {
		return Change{}, e
	}
	if e = change(ctx); e != nil {
		return Change{}, e
	}
	// ここからは適用済み。停止や要求元の切断で取り消されていても、失敗とは返さない。
	after, e := n.Index.Stats(context.WithoutCancel(ctx))
	if e != nil {
		slog.Warn("索引の変更は適用したが、件数を取得できません", "error", e, "peer_id", n.PeerID, "query_id", "", "hops_remaining", 0)
		return Change{}, nil
	}
	c := Change{Documents: after.Documents, Counted: true}
	if before.Documents > after.Documents {
		c.Removed = before.Documents - after.Documents
	}
	return c, nil
}
