package node

import "context"

func (n *Node) stopping() bool { n.mu.Lock(); defer n.mu.Unlock(); return n.stoppingLocked() }

// 以下の2つはnode.muを保持して呼ぶ。

func (n *Node) stoppingLocked() bool { return n.draining || n.ctx.Err() != nil }

// settleLockedは、停止中に最後の処理が終わったことをDrainへ知らせる。
func (n *Node) settleLocked() {
	if !n.draining || len(n.jobs)+n.writes > 0 {
		return
	}
	select {
	case <-n.drained:
	default:
		close(n.drained)
	}
}

// StopAcceptingは新しい検索と索引の変更を断る。進行中の検索は続け、その結果も受け取る。
func (n *Node) StopAccepting() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.draining = true
	n.settleLocked()
}

// Stoppingは停止処理に入っているかを返す。
func (n *Node) Stopping() bool { return n.stopping() }

// DrainはStopAcceptingの後、進行中の処理が終わるかctxが終わるまで待つ。
// 残った件数を返す。残りはCloseで取り消す。
func (n *Node) Drain(ctx context.Context) int {
	select {
	case <-n.drained:
	case <-ctx.Done():
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.jobs) + n.writes
}
