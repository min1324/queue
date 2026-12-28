package queue_test

import (
	"math/rand"
	"runtime"
	"sync"
	"testing"

	"github.com/min1324/queue"
)

const (

	// stressTestCap 压力测试队列容量
	stressTestShortCap  = 1 << 6
	stressTestMiddleCap = 1 << 10
	stressTestLargeCap  = 1 << 15
	// shortTestCap 短测试队列容量
)

type NormalMux = MuxRing[any]
type testQueue = queue.Type[any]

// ============================================================
// 不同容量基准测试
// ============================================================

// ============================================================
func bPushCapSmall(b *testing.B, q Interface) {
	q.Init(stressTestShortCap)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if !q.Push(i) {
				q.Pop()
			}
			i++
		}
	})
}

func bPushCapMedium(b *testing.B, q Interface) {
	q.Init(stressTestMiddleCap)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if !q.Push(i) {
				q.Pop()
			}
			i++
		}
	})
}

func bPushCapLarge(b *testing.B, q Interface) {
	q.Init(stressTestLargeCap)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if !q.Push(i) {
				q.Pop()
			}
			i++
		}
	})
}

// ============================================================
// 不同并发度基准测试
// ============================================================

func bPush1Goroutine(b *testing.B, q Interface) {
	q.Init(b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q.Push(i)
	}
}

func bPop1Goroutine(b *testing.B, q Interface) {
	q.Init(b.N)
	for i := 0; i < b.N; i++ {
		q.Push(i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q.Pop()
	}
}

func bPushPop1Goroutine(b *testing.B, q Interface) {
	q.Init(stressTestLargeCap)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q.Push(i)
		q.Pop()
	}
}

// ============================================================
// 生产者-消费者模式基准测试
// ============================================================

func bProducerConsumer(b *testing.B, q Interface) {
	q.Init(stressTestLargeCap)

	var wg sync.WaitGroup

	b.ResetTimer()

	// 生产者
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < b.N; i++ {
			for !q.Push(i) {
				runtime.Gosched()
			}
		}
	}()

	// 消费者
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < b.N; i++ {
			for {
				if _, ok := q.Pop(); ok {
					break
				}
				runtime.Gosched()
			}
		}
	}()

	wg.Wait()
}

func bMultiProducerConsumer(b *testing.B, q Interface) {
	q.Init(stressTestMiddleCap)

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			for !q.Push(i) {
				runtime.Gosched()
			}
			q.Pop()
			i++
		}
	})
}

func bBatchShort(b *testing.B, q Interface) {
	queueSize := stressTestShortCap
	q.Init(queueSize << 2)

	// 预填充数据
	vals := make([]any, queueSize)
	for i := 0; i < queueSize; i++ {
		vals[i] = i
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rand.Intn(2) == 0 {
			q.BatchPush(vals...)
		} else {
			q.BatchPop(queueSize)
		}
	}
}

func bBatchConcurrent(b *testing.B, q Interface) {
	var (
		batchSize = stressTestMiddleCap
	)

	q.Init(batchSize << 2)
	// 准备批量数据
	vals := make([]any, batchSize)
	for i := 0; i < batchSize; i++ {
		vals[i] = i
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		if rand.Intn(2) == 0 {
			for pb.Next() {
				q.BatchPush(vals...)
			}
		} else {
			for pb.Next() {
				q.BatchPop(batchSize)
			}
		}
	})
}

func bClean(b *testing.B, q Interface) {
	var (
		queueSize = stressTestShortCap
	)
	q.Init(queueSize)

	// 预填充数据
	vals := make([]any, queueSize)
	for i := 0; i < queueSize; i++ {
		vals[i] = i
	}
	q.BatchPush(vals...)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q.Clean()
		// 重新填充数据
		q.BatchPush(vals...)
	}
}

func bHead(b *testing.B, q Interface) {
	q.Init(stressTestShortCap)
	q.Push(2)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = q.Head()
		}
	})
}

func bTail(b *testing.B, q Interface) {
	q.Init(stressTestShortCap)
	q.Push(2)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = q.Tail()
		}
	})
}

// ===================================== testQueue =====================================

func BenchmarkPushCapSmall_testQueue(b *testing.B) {
	bPushCapSmall(b, &testQueue{})
}

func BenchmarkPushCapMedium_testQueue(b *testing.B) {
	bPushCapMedium(b, &testQueue{})
}

func BenchmarkPushCapLarge_testQueue(b *testing.B) {
	bPushCapLarge(b, &testQueue{})
}
func BenchmarkPush1Goroutine_testQueue(b *testing.B) {
	bPush1Goroutine(b, &testQueue{})
}

func BenchmarkPop1Goroutine_testQueue(b *testing.B) {
	bPop1Goroutine(b, &testQueue{})
}

func BenchmarkPushPop1Goroutine_testQueue(b *testing.B) {
	bPushPop1Goroutine(b, &testQueue{})
}
func BenchmarkProducerConsumer_testQueue(b *testing.B) {
	bProducerConsumer(b, &testQueue{})
}
func BenchmarkMultiProducerConsumer_testQueue(b *testing.B) {
	bMultiProducerConsumer(b, &testQueue{})
}

func BenchmarkPopBatch_testQueue(b *testing.B) {
	bBatchShort(b, &testQueue{})
}
func BenchmarkBatchConcurrent_testQueue(b *testing.B) {
	bBatchConcurrent(b, &testQueue{})
}
func BenchmarkClean_testQueue(b *testing.B) {
	bClean(b, &testQueue{})
}

func BenchmarkHead_testQueue(b *testing.B) {
	bHead(b, &testQueue{})
}

func BenchmarkTail_testQueue(b *testing.B) {
	bTail(b, &testQueue{})
}

// ==================================== NormalMux =====================================

func BenchmarkPushCapSmall_NormalMux(b *testing.B) {
	bPushCapSmall(b, &NormalMux{})
}

func BenchmarkPushCapMedium_NormalMux(b *testing.B) {
	bPushCapMedium(b, &NormalMux{})
}

func BenchmarkPushCapLarge_NormalMux(b *testing.B) {
	bPushCapLarge(b, &NormalMux{})
}
func BenchmarkPush1Goroutine_NormalMux(b *testing.B) {
	bPush1Goroutine(b, &NormalMux{})
}

func BenchmarkPop1Goroutine_NormalMux(b *testing.B) {
	bPop1Goroutine(b, &NormalMux{})
}

func BenchmarkPushPop1Goroutine_NormalMux(b *testing.B) {
	bPushPop1Goroutine(b, &NormalMux{})
}
func BenchmarkProducerConsumer_NormalMux(b *testing.B) {
	bProducerConsumer(b, &NormalMux{})
}
func BenchmarkMultiProducerConsumer_NormalMux(b *testing.B) {
	bMultiProducerConsumer(b, &NormalMux{})
}

func BenchmarkPopBatch_NormalMux(b *testing.B) {
	bBatchShort(b, &NormalMux{})
}
func BenchmarkBatchConcurrent_NormalMux(b *testing.B) {
	bBatchConcurrent(b, &NormalMux{})
}
func BenchmarkClean_NormalMux(b *testing.B) {
	bClean(b, &NormalMux{})
}

func BenchmarkHead_NormalMux(b *testing.B) {
	bHead(b, &NormalMux{})
}

func BenchmarkTail_NormalMux(b *testing.B) {
	bTail(b, &NormalMux{})
}
