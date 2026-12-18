package queue

import (
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"
)

var errMuxRingFull error = errors.New("MuxRing[T any]: queue full")

// NewRing 创建一个双锁环形队列.
func NewRing[T any](cap int) *MuxRing[T] {
	var q MuxRing[T]
	q.Init(cap)
	return &q
}

// MuxRing[T any] 双锁环形队列.
type MuxRing[T any] struct {
	// 如果同时获取push和pop锁，必须先push后pop
	pushMux sync.Mutex   // 控制Push操作
	popMux  sync.RWMutex // 控制Pop操作

	cap  uint64 // 队列容量,为0时表示未初始化
	mask uint64 // 2^n-1 > cap

	tail atomic.Uint64 // 指向下次取出数据的位置:tail&mask
	head atomic.Uint64 // 指向下次写入数据的位置:head&mask

	// 环形缓冲区存储区。
	//
	// 容量为2^n，其中 n 是大于 cap 的最小正整数。
	//
	// tail == head+cap 表示队列已满，head == tail 表示队列为空。
	data []muxEntry[T]
}

func (q *MuxRing[T]) isInit() bool {
	return q.cap > 0
}

// 必须在锁里面调用
func (q *MuxRing[T]) initInLock(cap int) {
	if cap < 1 {
		cap = DefaultCap
	}
	if cap > MaxCap {
		cap = MaxCap
	}
	q.mask = kfifo(uint64(cap))
	q.head.Store(0)
	q.tail.Store(0)
	q.data = make([]muxEntry[T], q.mask+1)

	// cap必须最后写入
	q.cap = uint64(cap)
}

// Init 初始化队列，cap为0时使用默认值DefaultCap，cap大于MaxCap时使用MaxCap.
// 如果队列已经初始化，则不做任何操作.
func (q *MuxRing[T]) Init(cap int) {
	if q.isInit() {
		return
	}
	q.pushMux.Lock()
	defer q.pushMux.Unlock()
	if q.data == nil {
		q.initInLock(cap)
	}
}

// Len 返回队列中元素个数.
func (q *MuxRing[T]) Len() int {
	tail := q.tail.Load()
	head := q.head.Load()
	return int(tail - head)
}

// Cap 返回队列容量.
func (q *MuxRing[T]) Cap() int {
	return int(q.cap)
}

// Empty 返回队列是否为空.
func (q *MuxRing[T]) Empty() bool {
	return q.tail.Load() == q.head.Load()
}

// Full 返回队列是否已满.
func (q *MuxRing[T]) Full() bool {
	return q.tail.Load() == q.head.Load()+q.cap
}

// Push 向队列尾部添加一个元素.
func (q *MuxRing[T]) Push(val T) bool {
	if q.Full() && q.cap > 0 {
		return false
	}
	q.pushMux.Lock()
	defer q.pushMux.Unlock()
	if q.data == nil {
		q.initInLock(DefaultCap)
	}
	tail := q.tail.Load()
	head := q.head.Load()
	if tail-head >= q.cap {
		return false
	}
	// 先增tail，再写入数据,提高pop的并发性
	q.tail.Add(1)
	slot := &q.data[tail&q.mask]
	slot.store(val)
	return true
}

// Pop 从队列取出队头元素.
func (q *MuxRing[T]) Pop() (val T, ok bool) {
	if q.Empty() {
		return val, false
	}
	q.popMux.Lock()
	defer q.popMux.Unlock()
	tail := q.tail.Load()
	head := q.head.Load()
	if tail == head {
		return val, false
	}
	slot := &q.data[head&q.mask]
	if !slot.isUsed() {
		// 还没写入完成
		return val, false
	}
	val, _ = slot.LoadAndDelete()
	q.head.Add(1)
	return val, true
}

// BatchPush 向队列尾部添加多个元素.非全量写入时，返回实际写入的元素个数.
func (q *MuxRing[T]) BatchPush(val ...T) (int, error) {
	if len(val) < 1 {
		return 0, nil
	}

	tail := q.tail.Load()
	head := q.head.Load()
	availbale := int(q.cap - (tail - head))
	if availbale < 0 {
		return 0, errMuxRingFull
	}
	q.pushMux.Lock()
	defer q.pushMux.Unlock()
	if q.data == nil {
		q.initInLock(DefaultCap)
	}

	tail = q.tail.Load()
	head = q.head.Load()
	availbale = int(q.cap - (tail - head))
	if availbale < 0 {
		return 0, errMuxRingFull
	}
	if availbale > len(val) {
		availbale = len(val)
	}
	q.tail.Add(uint64(availbale))
	mask := q.mask
	for i := 0; i < availbale; i++ {
		slot := &q.data[(tail+uint64(i))&mask]
		slot.store(val[i])
	}
	return availbale, nil
}

// BatchPop 从队列取出队头多个元素.
// count是期望取出的元素个数，实际取出的元素个数可能小于count.
func (q *MuxRing[T]) BatchPop(count int) []T {
	if count < 1 || q.Empty() {
		return nil
	}
	q.popMux.Lock()
	defer q.popMux.Unlock()
	tail := q.tail.Load()
	head := q.head.Load()
	if head >= tail {
		return nil
	}
	availbale := int(tail - head)
	if availbale > count {
		availbale = count
	}
	result := make([]T, 0, availbale)
	mask := q.mask
	for i := 0; i < availbale; i++ {
		slot := &q.data[(head+uint64(i))&mask]
		if !slot.isUsed() {
			break // 遇到未就绪数据，终止
		}
		v, _ := slot.LoadAndDelete()
		result = append(result, v)
	}
	q.head.Add(uint64(len(result)))
	return result
}

// Head 返回队列头元素，不删除.
func (q *MuxRing[T]) Head() (val T, ok bool) {
	if q.Empty() {
		return val, false
	}
	q.popMux.RLock()
	defer q.popMux.RUnlock()
	tail := q.tail.Load()
	head := q.head.Load()
	if tail == head {
		return val, false
	}
	slot := &q.data[head&q.mask]
	if !slot.isUsed() {
		return val, false
	}
	val = slot.load()
	return val, true

}

// Tail 返回队列尾元素，不删除.
func (q *MuxRing[T]) Tail() (val T, ok bool) {
	if q.Empty() {
		return val, false
	}
	q.popMux.RLock()
	defer q.popMux.RUnlock()
	tail := q.tail.Load()
	head := q.head.Load()
	if tail == head {
		return val, false
	}
	slot := &q.data[(tail-1)&q.mask]
	if !slot.isUsed() {
		return val, false
	}
	val = slot.load()
	return val, true
}

// All 返回队列所有元素，不删除.
func (q *MuxRing[T]) All() []T {
	if q.Empty() {
		return nil
	}
	q.popMux.Lock()
	defer q.popMux.Unlock()
	tail := q.tail.Load()
	head := q.head.Load()
	mask := q.mask
	if tail == head {
		return nil
	}

	var result = make([]T, 0, int(tail-head))
	for i := head; i < tail; i++ {
		slot := &q.data[i&mask]
		if !slot.isUsed() {
			break // 遇到未就绪数据，终止
		}
		v := slot.load()
		result = append(result, v)
	}
	return result
}

// Clean 清空队列。
func (q *MuxRing[T]) Clean() {
	if q.Empty() {
		return
	}
	unlock := lockBoth(&q.pushMux, &q.popMux)
	defer unlock()

	head := q.head.Load()
	tail := q.tail.Load()
	// tail == head+cap 表示队列已满，head == tail 表示队列为空。
	q.head.Store(tail)
	for i := head; i < tail; i++ {
		slot := &q.data[i&q.mask]
		slot.delete()
	}
}

// 根据地址大小顺序加锁，防止死锁
func lockBoth(a, b sync.Locker) (unlock func()) {
	if uintptr(unsafe.Pointer(&a)) < uintptr(unsafe.Pointer(&b)) {
		a.Lock()
		b.Lock()
		return func() {
			b.Unlock()
			a.Unlock()
		}
	}
	b.Lock()
	a.Lock()
	return func() {
		a.Unlock()
		b.Unlock()
	}
}

// func (q *MuxRing[T]) Peek(index int) (val T, ok bool) {
// 	if q.Empty() {
// 		return val, false
// 	}
// 	q.popMux.RLock()
// 	defer q.popMux.RUnlock()
// 	tail := q.tail.Load()
// 	head := q.head.Load()
// 	if tail == head {
// 		return val, false
// 	}
// 	if index < 0 || index >= int(tail-head) {
// 		return val, false
// 	}
// 	slot := &q.data[(head+uint64(index))&q.mask]
// 	if !slot.isUsed() {
// 		return val, false
// 	}
// 	val = slot.load()
// 	return val, true
// }

type muxEntry[T any] struct {
	// 是否被使用
	// 读操作必须先判断是否被使用，然后再读取
	// 写操作必须先写数据，然后才设置被使用
	use  atomic.Bool
	data T
}

func (l *muxEntry[T]) isUsed() bool {
	return l.use.Load()
}

func (l *muxEntry[T]) load() T {
	val := l.data
	return val
}

func (l *muxEntry[T]) store(val T) {
	l.data = val
	l.use.Store(true)
}

func (l *muxEntry[T]) delete() {
	var zero T
	l.data = zero
	l.use.Store(false)
}

func (l *muxEntry[T]) LoadAndDelete() (val T, loaded bool) {
	if !l.use.Load() {
		return val, false
	}
	var zero T
	val = l.data
	l.data = zero
	l.use.Store(false)
	return val, true
}
