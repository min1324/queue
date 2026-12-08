package queue

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

// ======================== entry ========================
type typeEntry[T any] struct {
	// pos 是一个递增值
	// 初始化时，给每个编号，从0开始，直到cap
	// push时，先检测 pos == tail，再 CAS(tail+1)预约该位置
	// 预约成功后，写入数据，最后通过pos = tail+1 发布
	// pop时，先检测 pos == head+1,（+1是因为push写入把pos+1发布），
	// 再 CAS(head+1)预约该位置，取出数据，
	// 最后通过 pos = head+mark+1 发布,(+mark+1是下一轮push时tail==pos位置)
	pos   uint64
	value T
}

// ------------------------ LockFree ------------------------

// Type[T] 是一个无锁环形缓冲区队列的实现。
type Type[T any] struct {
	once sync.Once

	cap  uint64 // 队列实际容量
	mask uint64 // 2^n-1 > cap, 用于取模计算

	tail atomic.Uint64 // 指向下次写入数据的位置 (tail & mod)
	_    [cacheLineSize - unsafe.Sizeof(atomic.Uint64{})]byte
	head atomic.Uint64 // 指向下次读取数据的位置 (head & mod)
	_    [cacheLineSize - unsafe.Sizeof(atomic.Uint64{})]byte

	// 环形缓冲区存储区。
	//
	// 容量为2^n，其中 n 是大于 cap 的最小正整数。
	//
	// tail == head+cap 表示队列已满，head == tail 表示队列为空。
	//
	// 槽位状态语义：
	//   - tail == e.pos: 槽位为空（可 Push，对 Pop 表示队列为空）
	//   - tail < e.pos: 槽位已占用（可 Pop，对 Push 表示队列已满）
	// 状态转换规则：
	//   - 只有 Push 能将槽位从 e.pos 变为非 e.pos+1
	//   - 只有 Pop 能将槽位从 e.pos+1 变为 e.pos+mark+1
	entries []typeEntry[T]
}

// Init 初始化队列，只执行一次
func (q *Type[T]) Init(cap int) {
	q.lazyInit(cap)
}

func (q *Type[T]) lazyInit(cap int) {
	q.once.Do(func() {
		if cap < 1 {
			cap = DefaultCap
		}
		if cap > MaxCap {
			cap = MaxCap
		}
		mask := kfifo(uint64(cap))

		q.head.Store(0)
		q.tail.Store(0)
		q.mask = mask
		q.entries = make([]typeEntry[T], mask+1)
		for i := range q.entries {
			q.entries[i].pos = uint64(i)
		}
		atomic.StoreUint64(&q.cap, uint64(cap))
	})
}

// Len 返回队列元素个数
func (q *Type[T]) Len() int {
	tail := q.tail.Load()
	head := q.head.Load()
	return int(tail - head)
}

// Cap 返回队列最大容量
func (q *Type[T]) Cap() int {
	return int(q.cap)
}

// Empty 返回队列是否为空
func (q *Type[T]) Empty() bool {
	return q.tail.Load() == q.head.Load()
}

// Full 返回队列是否已满
func (q *Type[T]) Full() bool {
	return q.tail.Load() == q.head.Load()+q.cap
}

// Push 是一个无锁队列的入队方法
func (q *Type[T]) Push(val T) bool {
	q.lazyInit(DefaultCap)
	var head, tail uint64
	var slot *typeEntry[T]
	for {
		tail = q.tail.Load()
		head = q.head.Load()
		if tail-head >= q.cap {
			return false // 队列已满。
		}
		slot = &q.entries[tail&q.mask]
		slotPos := atomic.LoadUint64(&slot.pos)
		if slotPos == tail {
			if q.tail.CompareAndSwap(tail, tail+1) {
				break
			}
		}
		runtime.Gosched()

		// dif := int64(slotPos) - int64(tail)
		// if dif == 0 {
		// 	if q.tail.CompareAndSwap(tail, tail+1) {
		// 		break
		// 	}
		// 	// } else if dif < 0 {
		// 	// 	return false // 队列已满。
		// 	// } else {
		// 	// 	// 已经被其他goroutine占用，等待
		// 	// 	runtime.Gosched()
		// }
		// runtime.Gosched()
	}
	slot.value = val
	atomic.StoreUint64(&slot.pos, tail+1)
	return true
}

// Pop 是一个无锁队列的出队操作方法
// 它从队列中取出一个元素，如果队列为空则返回 (nil, false)
func (q *Type[T]) Pop() (val T, ok bool) {
	var head, tail uint64
	var slot *typeEntry[T]
	for {
		tail = q.tail.Load()
		head = q.head.Load()
		if head == tail {
			var zero T
			return zero, false // 队列为空。
		}
		slot = &q.entries[head&q.mask]
		slotPos := atomic.LoadUint64(&slot.pos)
		if slotPos == head+1 {
			if q.head.CompareAndSwap(head, head+1) {
				break
			}
		}
		runtime.Gosched()

		// dif := int64(slotPos) - int64(head+1)
		// if dif == 0 {
		// 	if q.head.CompareAndSwap(head, head+1) {
		// 		break
		// 	}
		// 	// } else if dif < 0 {
		// 	// 	var zero T
		// 	// 	return zero, false // 队列为空。
		// 	// } else {
		// 	// 	// 已经被其他goroutine占用，等待
		// 	// 	runtime.Gosched()
		// }
		// runtime.Gosched()
	}
	var zero T
	val = slot.value
	slot.value = zero
	atomic.StoreUint64(&slot.pos, head+q.mask+1)
	return val, true
}

// PushBetch 是一个批量尽可能推入方法
// 返回成功推入队列的元素数量
// 错误分为：队列满和并发cas失败
func (q *Type[T]) BatchPush(vals ...T) (n int, err error) {
	if len(vals) < 1 {
		return 0, nil
	}
	q.lazyInit(DefaultCap)

	tail := q.tail.Load()
	head := q.head.Load()
	// 计算队列中可用的槽位数
	available := int(q.cap - (tail - head))
	if available < 1 {
		return 0, errLockFreeFull // 队列已满。
	}
	if available > len(vals) {
		available = len(vals)
	}

	// 预检测所有槽位是否可用
	mask := q.mask
	for i := 0; i < available; i++ {
		curPos := tail + uint64(i)
		slot := &q.entries[curPos&mask]
		if atomic.LoadUint64(&slot.pos) != curPos {
			available = i
			break
		}
	}

	// 尝试更新队列尾部位置
	newTail := tail + uint64(available)
	if !q.tail.CompareAndSwap(tail, newTail) {
		return 0, errBatchCASFail
	}

	// 批量写入数据到队列
	for i := 0; i < available; i++ {
		curPos := tail + uint64(i)
		slot := &q.entries[curPos&mask]
		slot.value = vals[i]
		atomic.StoreUint64(&slot.pos, curPos+1)
	}
	return available, nil
}

// BatchPop 是一个从无锁队列中批量弹出元素的方法
// 它接收一个整数参数 count，表示希望弹出的元素数量
// 返回实际弹出的元素数量元素的切片
func (q *Type[T]) BatchPop(count int) []T {
	if count < 1 {
		return nil
	}

	head := q.head.Load()
	tail := q.tail.Load()

	available := int(tail - head)
	if available < 1 {
		return nil
	}
	if available > count {
		available = count
	}
	mask := q.mask
	for i := 0; i < available; i++ {
		curPos := head + uint64(i)
		slot := &q.entries[curPos&mask]
		if atomic.LoadUint64(&slot.pos) != curPos+1 {
			available = i
			break
		}
	}
	newHead := head + uint64(available)
	if !q.head.CompareAndSwap(head, newHead) {
		return nil
	}

	result := make([]T, available)
	var zero T
	for i := 0; i < available; i++ {
		curPos := head + uint64(i)
		slot := &q.entries[curPos&mask]
		result[i] = slot.value
		slot.value = zero
		atomic.StoreUint64(&slot.pos, curPos+q.mask+1)
	}
	return result
}

// Head 返回队列头部元素
func (q *Type[T]) Head() (val T, ok bool) {
	head := q.head.Load()
	slot := &q.entries[head&q.mask]
	slotPos := atomic.LoadUint64(&slot.pos)
	if int64(slotPos) == int64(head+1) {
		return slot.value, true
	}
	var zero T
	return zero, true
}

// Head 返回队列尾部元素
func (q *Type[T]) Tail() (val T, ok bool) {
	tail := q.tail.Load()
	head := q.head.Load()
	if head == tail {
		var zero T
		return zero, false // 队列为空。
	}
	lastPos := tail - 1
	slot := &q.entries[lastPos&q.mask]
	slotPos := atomic.LoadUint64(&slot.pos)
	if int64(slotPos) == int64(lastPos+1) {
		return slot.value, true
	}
	var zero T
	return zero, true
}

// Clean 清空队列
func (q *Type[T]) Clean() {
	for {
		tail := q.tail.Load()
		head := q.head.Load()
		if head == tail {
			return // 队列为空。
		}
		size := int(tail - head)
		if !q.head.CompareAndSwap(head, tail) {
			continue
		}
		var zero T
		for i := 0; i < size; i++ {
			curPos := head + uint64(i)
			slot := &q.entries[curPos&q.mask]
			slot.value = zero
			atomic.StoreUint64(&slot.pos, curPos+q.mask+1)
		}
	}
}

// All 返回队列所有元素，并发读写影响性能
func (q *Type[T]) All() []T {
	tail := q.tail.Load()
	head := q.head.Load()
	lenght := tail - head
	if lenght == 0 {
		return nil // 队列为空。
	}
	result := make([]T, 0, lenght)

	for i := uint64(0); i < lenght; i++ {
		curPos := head + i
		slot := &q.entries[curPos&q.mask]
		if int64(atomic.LoadUint64(&slot.pos)) == int64(curPos+1) {
			result = append(result, slot.value)
		}
	}
	return result
}
