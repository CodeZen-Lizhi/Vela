package records

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
)

// TestRecordListScale 在隔离数据库验证百万条摘要和二十条真实本机长流并存时的分页及活动更新。
// 需显式设置 VELA_RECORD_SCALE=1，避免常规回归创建大文件。
func TestRecordListScale(t *testing.T) {
	if os.Getenv("VELA_RECORD_SCALE") != "1" {
		t.Skip("仅在记录规模验收时运行")
	}
	s, _ := fixture(t)
	ctx := context.Background()
	now := s.now().UnixMilli()
	t.Logf("%s %s/%s %d CPUs", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	// 分批插入近二十天的合成摘要，避免将整个数据集构造在内存中。
	for base := 0; base < 1000000; base += 10000 {
		_, err := s.db.Exec(`WITH RECURSIVE seq(n) AS (SELECT ?+1 UNION ALL SELECT n+1 FROM seq WHERE n<?+10000),
        sample AS (SELECT printf('history-%07d',n) id, ?-n*1700 ts FROM seq)
        INSERT INTO request_records(id,started_at,ended_at,model_id,provider_id,protocol,source,state,search,document)
        SELECT id,ts,ts+250,'m1','p1','openai','gateway','success',id||' m1 p1 openai chat',
        json_object('id',id,'startedAt',ts,'endedAt',ts+250,'modelId','m1','providerId','p1','protocol','openai','source','gateway','state','success','type','chat','modelName','测试模型','providerName','测试供应商') FROM sample`, base, base, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	var dbBytes int64
	if err := s.db.QueryRow("SELECT page_count*page_size FROM pragma_page_count,pragma_page_size").Scan(&dbBytes); err != nil {
		t.Fatal(err)
	}
	t.Logf("SQLite %.1f MiB", float64(dbBytes)/(1<<20))
	release := make(chan struct{})
	started := make(chan struct{}, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\n")
		w.(http.Flusher).Flush()
		started <- struct{}{}
		<-release
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	end := sync.OnceFunc(func() { close(release) })
	defer end()
	var wg sync.WaitGroup
	client := &http.Client{Transport: &Transport{Base: http.DefaultTransport}}
	for range 20 {
		wg.Go(func() {
			reqCtx, finish, err := s.Begin(ctx, Input{ModelID: "m1", Type: "chat", Protocol: "openai", Stream: true})
			if err != nil {
				t.Error(err)
				return
			}
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := client.Do(req)
			if err == nil {
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			if err != nil {
				t.Error(err)
			}
			if e := finish(err); e != nil {
				t.Error(e)
			}
		})
	}
	timeout := time.After(20 * time.Second)
	for range 20 {
		select {
		case <-started:
		case <-timeout:
			t.Fatal("流未全部开启")
		}
	}
	start := time.Now()
	full, err := s.Query(ctx, Query{})
	if err != nil || full.Summary.Total != 1000020 || full.Summary.Active != 20 {
		t.Fatalf("完整查询 %+v %v", full.Summary, err)
	}
	t.Logf("原完整查询 %v", time.Since(start))
	ids := make([]string, 0, 20)
	for _, r := range full.Records {
		ids = append(ids, r.ID)
	}
	for _, tc := range []struct {
		name  string
		q     Query
		total int64
	}{{"首页", Query{}, 1000020}, {"重复首页", Query{}, 1000020}, {"第二页", Query{Page: 2, Before: full.Before}, 1000020}, {"末页", Query{Page: 50001, Before: full.Before}, 1000020}, {"关键词", Query{Search: "history-090"}, 10000}} {
		start = time.Now()
		p, err := s.List(ctx, tc.q)
		if err != nil || p.Total != tc.total || len(p.Records) != 20 {
			t.Fatalf("%s %d %d %v", tc.name, p.Total, len(p.Records), err)
		}
		t.Logf("%s %v 首行 %s", tc.name, time.Since(start), p.Records[0].ID)
		start = time.Now()
		rows, err := s.Active(ctx, ids)
		if err != nil || len(rows) != 20 {
			t.Fatalf("活动查询 %d %v", len(rows), err)
		}
		for _, r := range rows {
			if r.State != "active" {
				t.Fatal(r.State)
			}
		}
		t.Logf("活动更新 %v", time.Since(start))
	}
	end()
	wg.Wait()
	rows, err := s.Active(ctx, ids)
	if err != nil || len(rows) != 20 {
		t.Fatalf("收尾 %d %v", len(rows), err)
	}
	for _, r := range rows {
		if r.State == "active" {
			t.Fatal(r.ID)
		}
	}
}
