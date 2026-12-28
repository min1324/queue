package queue_test

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/min1324/queue"
)

const (
	testShortCap = 1 << 6
	testCap      = 1 << 10
	defaultCap   = queue.DefaultCap
)

func perQueue(t *testing.T, f func(t *testing.T, q Interface)) {
	var arrQueue = [...]Interface{
		&queue.LockFree{},
		&queue.MuxRing[any]{},
		&queue.Type[any]{},
	}

	for _, q := range arrQueue {
		t.Run(fmt.Sprintf("%T", q), func(t *testing.T) {
			f(t, q)
		})
	}
}

func checkEqual(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ============================================================
// 基础功能测试
// ============================================================

// 初始化前测试
func TestBeforeInit(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		if q.Len() != 0 || q.Cap() != 0 || !q.Empty() {
			t.Fatal("Queue is not empty before initialization")
		}
		// 初始化
		q.Init(testShortCap)
		if q.Len() != 0 || q.Cap() != testShortCap || !q.Empty() {
			t.Fatalf("Queue 初始化不为空.len:%v,cap:%v,empty:%v", q.Len(), q.Cap(), q.Empty())
		}
		// 重复初始化, 只初始化一次测试
		q.Init(testCap)
		if q.Len() != 0 || q.Cap() != testShortCap || !q.Empty() {
			t.Fatalf("Queue 再次初始化错误.len:%v,cap:%v,empty:%v", q.Len(), q.Cap(), q.Empty())
		}

	})
}

// push自动初始化测试
func TestAutoInit(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		if !q.Push("value") {
			t.Fatal("Push() 无法自动初始化.")
		}
		if q.Len() != 1 || q.Cap() != defaultCap || q.Empty() {
			t.Fatalf("Push自动初始化后出错.len:%v!=1,cap:%v!=%v,empty:%v", q.Len(), q.Cap(), defaultCap, q.Empty())
		}
	})
}

// 初始化容量测试
func TestInit(t *testing.T) {
	tests := []struct {
		name    string
		cap     int
		wantCap int
	}{
		{name: "正常初始化", cap: 5, wantCap: 5},
		{name: "初始化为0", cap: 0, wantCap: defaultCap},
		{name: "初始化为负数", cap: -1, wantCap: defaultCap},
		{name: "初始化为2的幂次减1", cap: testShortCap, wantCap: testShortCap},
		{name: "初始化为2的幂次", cap: testCap + 1, wantCap: testCap + 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			perQueue(t, func(t *testing.T, q Interface) {
				q.Init(tt.cap)
				if got := q.Cap(); got != tt.wantCap {
					t.Fatalf("Cap() = %d, want %d", got, tt.wantCap)
				}
			})
		})
	}
}

// Push测试
func TestPush(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		q.Init(testShortCap)
		for i := 0; i < testShortCap; i++ {
			if !q.Push(i) {
				t.Fatalf("Push(%v) = %v, want %v", i, false, true)
			}
		}
		if q.Len() != testShortCap || !q.Full() {
			t.Fatalf("Len() = %v, want %v,full:%v", q.Len(), testShortCap, q.Full())
		}
		if q.Push(testShortCap) {
			t.Fatalf("Push in Full, want %v", false)
		}
	})
}

func TestPop(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		q.Init(testShortCap)
		for i := 0; i < testShortCap; i++ {
			if !q.Push(i) {
				t.Fatalf("Push(%v) = %v, want %v", i, false, true)
			}
		}
		for i := 0; i < testShortCap; i++ {
			v, ok := q.Pop()
			if !ok || v != i {
				t.Fatalf("Pop(%v) = %v, want %v", i, v, i)
			}
		}
		// 重复Pop
		if _, ok := q.Pop(); ok {
			t.Fatalf("Pop in Empty, want %v", false)
		}
		// 重复Push，pop
		for i := 0; i < testShortCap; i++ {
			q.Push(i)
		}
		if q.Len() != testShortCap || !q.Full() {
			t.Fatalf("pop完后再次push, Len = %v, want %v,full:%v", q.Len(), testShortCap, q.Full())
		}
		for i := 0; i < testShortCap; i++ {
			v, ok := q.Pop()
			if !ok || v != i {
				t.Fatalf("重复push后 Pop(%v) = %v, want %v", i, v, i)
			}
		}
	})
}

func TestBatchUnInit(t *testing.T) {
	arr := []any{1, 2, 3, 4, 5}
	// 未初始化测试
	perQueue(t, func(t *testing.T, q Interface) {
		if got := q.BatchPop(1); len(got) != 0 {
			t.Fatalf("未初始化 BatchPop(%v) = %v, want %v", 1, got, 0)
		}
		n, err := q.BatchPush(arr...)
		if n != len(arr) || err != nil {
			t.Fatalf("未初始化 BatchPush() = %v, want %v", n, len(arr))
		}
		if q.Len() != len(arr) || q.Empty() || q.Cap() != defaultCap {
			t.Fatalf("未初始化 BatchPush后, Len = %v, want %v,empty:%v,cap:%v", q.Len(), len(arr), q.Empty(), q.Cap())
		}
	})
}

// 批量操作测试
func TestBatch(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		// 初始化
		q.Init(testShortCap)
		chunkNum := testShortCap >> 2
		chunk := make([]any, chunkNum)
		for i := 0; i < chunkNum; i++ {
			chunk[i] = i
		}
		// BatchPush
		for i := 0; i < 4; i++ {
			n, err := q.BatchPush(chunk...)
			if err != nil || n != chunkNum {
				t.Fatalf("BatchPush(chunk) = %v,%v, want %v,%v", n, err, chunkNum, nil)
			}
		}
		if q.Len() != testShortCap || !q.Full() {
			t.Fatalf("BatchPush后, Len = %v, want %v,full:%v", q.Len(), testShortCap, q.Full())
		}
		// 验证 BatchPop
		for i := 0; i < 4; i++ {
			got := q.BatchPop(chunkNum)
			if !checkEqual(got, chunk) {
				t.Fatalf("BatchPop(chunk) = %v, want %v", got, chunk)
			}
		}
		// BatchPop 空
		if got := q.BatchPop(q.Len()); len(got) > 0 {
			t.Fatalf("BatchPop Empty,got%v, want nil", got)
		}

		// 重复验证 BatchPush
		for i := 0; i < 4; i++ {
			n, err := q.BatchPush(chunk...)
			if err != nil || n != chunkNum {
				t.Fatalf("重复 BatchPush(chunk) = %v,%v, want %v,%v", n, err, len(chunk), nil)
			}
		}
		if q.Len() != testShortCap || !q.Full() {
			t.Fatalf("重复 BatchPush后, Len = %v, want %v,full:%v", q.Len(), testShortCap, q.Full())
		}
		// BatchPush 在满队列
		n, err := q.BatchPush(chunk...)
		if n != 0 || err == nil {
			t.Fatalf("重复 BatchPush(%v) = %v,%v, want %v,err", len(chunk), n, err, 0)
		}
		// BatchPop 全部
		for i := 0; i < 4; i++ {
			got := q.BatchPop(chunkNum)
			if !checkEqual(got, chunk) {
				t.Fatalf("重复 BatchPop(chunk) = %v, want %v", got, chunk)
			}
		}
		// q.Clean()
		// BatchPop 部分测试
		q.BatchPush(chunk...)
		got := q.BatchPop(chunkNum >> 1)
		if !checkEqual(got, chunk[:chunkNum>>1]) {
			t.Fatalf("BatchPop(chunk) = %v, want %v", got, chunk[:chunkNum>>1])
		}
		// pop剩余
		got = q.BatchPop(q.Len())
		if !checkEqual(got, chunk[chunkNum>>1:]) {
			t.Fatalf("BatchPop(rest) = %v, want %v", got, chunk[chunkNum>>1:])
		}
	})
}

// 其他公共函数测试
func TestOther(t *testing.T) {

	perQueue(t, func(t *testing.T, q Interface) {
		// 未初始化前调用
		if v, ok := q.Head(); ok {
			t.Fatalf("未初始化 Head() = %v, %v", v, ok)
		}
		if v, ok := q.Tail(); ok {
			t.Fatalf("未初始化 Tail() = %v, %v", v, ok)
		}
		if got := q.All(); len(got) != 0 {
			t.Fatalf("未初始化 All() = %v", got)
		}
		q.Clean()
		if q.Len() != 0 || !q.Empty() {
			t.Fatalf("未初始化 Clean() len:%v,Empty:%v", q.Len(), q.Empty())
		}
		// 初始化后调用
		q.Init(testShortCap)
		arr := []any{1, 2, 3, 4, 5}
		for _, v := range arr {
			q.Push(v)
		}
		// Head 应为 1
		head, ok := q.Head()
		if !ok || head != arr[0] {
			t.Fatalf("Head() = %v,%v, want %v,%v", head, ok, arr[0], true)
		}
		// Tail 应为 5
		tail, ok := q.Tail()
		if !ok || tail != arr[len(arr)-1] {
			t.Fatalf("Tail() = %v,%v, want %v,%v", tail, ok, arr[len(arr)-1], true)
		}
		// All
		got := q.All()
		if !checkEqual(arr, got) {
			t.Fatalf("All() = %v, want %v", got, arr)
		}
		q.Clean()
		if q.Len() != 0 || !q.Empty() {
			t.Fatalf("Clean() = %v,%v, want %v,%v", q.Len(), q.Empty(), 0, true)
		}
	})
}

func TestClean(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		q.Init(5)
		for i := 0; i < 5; i++ {
			q.Push(i)
		}
		q.Clean()
		if q.Len() != 0 || !q.Empty() {
			t.Fatalf("Clean() = %v,%v, want %v,%v", q.Len(), q.Empty(), 0, true)
		}
	})
}

// 并发测试
func TestConcurrentPushPop(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		tConcurrentPushPop(t, q)
	})
}

func tConcurrentPushPop(t *testing.T, q Interface) {
	const (
		producerCount    = 4
		consumerCount    = 4
		itemsPerProducer = 200
		totalItems       = producerCount * itemsPerProducer
	)

	q.Init(stressTestMiddleCap)

	start := make(chan struct{})
	stop := make(chan struct{})
	results := make(chan int, totalItems)
	var consumed int64
	var produced int64
	var workers sync.WaitGroup

	for producer := 0; producer < producerCount; producer++ {
		j := producer
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for i := 0; i < itemsPerProducer; i++ {
				value := j*itemsPerProducer + i
				for !q.Push(value) {
					select {
					case <-stop:
						return
					default:
						runtime.Gosched()
					}
				}
				atomic.AddInt64(&produced, 1)
			}
		}()
	}

	for consumer := 0; consumer < consumerCount; consumer++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for {
				select {
				case <-stop:
					return
				default:
					if consumed >= totalItems {
						return
					}
					vals := q.BatchPop(1)
					i := len(vals)
					if i > 0 {
						for _, val := range vals {
							results <- val.(int)
							atomic.AddInt64(&consumed, 1)
						}
					}
					// value, ok := q.Pop()
					// if ok {
					// 	results <- value.(int)
					// 	atomic.AddInt64(&consumed, 1)
					// }
				}
			}
		}()
	}

	finished := make(chan struct{})
	go func() {
		workers.Wait()
		close(finished)
	}()
	close(start)

	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		close(stop)
		t.Fatal("concurrent Push/Pop did not complete within 10 seconds")
	}

	if produced != totalItems {
		t.Fatalf("produced %d values, want %d", produced, totalItems)
	}

	if produced != consumed {
		t.Fatalf("produced (%d) != consumed (%d)", produced, consumed)
	}

	if got := len(results); got != totalItems {
		t.Fatalf("consumed %d values, want %d", got, totalItems)
	}

	seen := make([]bool, totalItems)
	for i := 0; i < totalItems; i++ {
		value := <-results
		if value < 0 || value >= totalItems {
			t.Fatalf("received out-of-range value %d", value)
		}
		if seen[value] {
			t.Fatalf("received duplicate value %d", value)
		}
		seen[value] = true
	}
	for value, ok := range seen {
		if !ok {
			t.Fatalf("value %d was not received", value)
		}
	}

	if got := q.Len(); got != 0 {
		t.Fatalf("Len() after concurrent drain = %d, want 0", got)
	}
	if _, ok := q.Pop(); ok {
		t.Fatal("Pop() succeeded after all produced values were consumed")
	}
}

func TestPushPopBatchConcurrent(t *testing.T) {
	perQueue(t, func(t *testing.T, q Interface) {
		pushPopBatchConcurrent(t, q)
	})
}

// 压力测试：验证并发环境下的批量操作性能
func pushPopBatchConcurrent(t *testing.T, q Interface) {
	const (
		numPusG       = 10
		numCumG       = 10
		numOperations = 100
		batchSize     = 10
		queueCap      = numOperations * batchSize * numPusG
	)

	q.Init(queueCap)
	var wg sync.WaitGroup
	popg := sync.WaitGroup{}

	stop := make(chan struct{})
	seenmap := sync.Map{}
	for i := 0; i < queueCap; i++ {
		seenmap.Store(i, false)
	}

	// 启动多个goroutine进行批量推送
	for i := 0; i < numPusG; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < numOperations; j++ {
				// 准备批量数据
				vals := make([]any, batchSize)
				for k := 0; k < batchSize; k++ {
					vals[k] = id*numOperations + j*batchSize + k
				}
				var idx = 0
				for idx < len(vals) {
					n, _ := q.BatchPush(vals[idx:]...)
					idx += n
				}
			}
		}(i)
	}
	var totalPop uint64
	for i := 0; i < numCumG; i++ {
		popg.Add(1)
		go func(id int) {
			defer popg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					res := q.BatchPop(numOperations)
					lres := len(res)
					if lres > 0 {
						for _, v := range res {
							seenmap.Store(v.(int), true)
						}
					}
					if atomic.AddUint64(&totalPop, uint64(lres)) == queueCap {
						return
					}
				}
			}
		}(i)
	}

	go func() {
		select {
		case <-time.After(time.Second * 10):
			if stop != nil {
				close(stop)
			}
		case <-stop:
			return
		}
	}()

	wg.Wait()
	popg.Wait()

	// 验证队列最终为空
	got := q.BatchPop(queueCap)
	remaining := len(got)
	if remaining != 0 || len(got) != 0 {
		t.Errorf("Expected queue to be empty, but has %d,%d items", len(got), remaining)
	}
	if totalPop != queueCap {
		t.Errorf("Expected to pop %d items, but popped %d", queueCap, totalPop)
	}
	for i := 0; i < queueCap; i++ {
		_, ok := seenmap.Load(i)
		if !ok {
			t.Errorf("Missing value %d", i)
		}
	}
	// seenmap.Range(func(key, value any) bool {
	// 	if !value.(bool) {
	// 		t.Errorf("Missing value %v", key)
	// 	}
	// 	return true
	// })
}

func TestPushAll(t *testing.T) {
	const queueCap = 8
	var q queue.LockFree
	q.Init(queueCap)

	// 测试1: 基本批量推送和弹出
	testData := []any{1, 2, 3, 4, 5}
	pushed, err := q.PushAll(testData...)
	if pushed != len(testData) || err != nil {
		t.Errorf("测试1: Expected to push %d items, but pushed %d,err:%v", len(testData), pushed, err)
	}

	testData = []any{6, 7, 8, 9, 10}
	pushed, err = q.PushAll(testData...)
	if pushed > 0 || err == nil {
		t.Errorf("测试1: Expected to push 0 items, but pushed %d,err:%v", pushed, err)
	}
	testData = []any{6, 7, 8}
	pushed, err = q.PushAll(testData...)
	if pushed != len(testData) || err != nil {
		t.Errorf("测试1: Expected to push %d items, but pushed %d,err:%v", len(testData), pushed, err)
	}

	// 批量弹出
	popped := q.BatchPop(10)
	actual := len(popped)
	if actual != 8 {
		t.Errorf("测试1: Expected to pop 8 items, but popped %d", actual)
	}

	// 验证数据一致性
	for i := 0; i < 8; i++ {
		if popped[i] != i+1 {
			t.Errorf("测试1: Expected %v, got %v", i+1, popped[i])
		}
	}
}
