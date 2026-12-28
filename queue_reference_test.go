package queue_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"
)

var errMuxRingFull error = errors.New("MuxRing[T any]: queue full")

// kfifo 返回 2^n-1，其中 2^n >= u，用于环形缓冲区的取模计算。
// 此位操作技术将值向上取整到下一个2的幂次减1，
// 使得可以通过按位与运算代替除法来实现高效的取模操作。
// kfifo(128) =127, kfifo(129) = 255。
// 如果 u 为 0 则返回 0，以避免下溢。
// 另见：Linux 内核 kfifo 实现。
func kfifo(u uint64) uint64 {
	if u == 0 {
		return 0
	}
	u -= 1 // 调整0值：确保最小结果
	u |= u >> 1
	u |= u >> 2
	u |= u >> 4
	u |= u >> 8
	u |= u >> 16
	u |= u >> 32 // 处理64位类型的高32位
	return u
}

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

// 统一获取槽位，以防越界
func (q *MuxRing[T]) slot(i uint64) *muxEntry[T] {
	return &q.data[i&q.mask]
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
	return q.Len() == 0
}

// Full 返回队列是否已满.
func (q *MuxRing[T]) Full() bool {
	return q.Len() == q.Cap()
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
	q.slot(tail).store(val)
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
	// 如果并发push还没完成写入数据，LoadAndDelete返回nil,false
	// 所以 push 先增tail，再写入数据是安全的.
	// 只有 push 完成写入数据，pop 才能成功删除数据.
	val, ok = q.slot(head).LoadAndDelete()
	if ok {
		q.head.Add(1)
	}
	return val, ok
}

// BatchPush 向队列尾部添加多个元素.非全量写入时，返回实际写入的元素个数.
func (q *MuxRing[T]) BatchPush(val ...T) (int, error) {
	if len(val) < 1 {
		return 0, nil
	}
	if q.Full() && q.Cap() > 0 {
		return 0, errMuxRingFull
	}
	q.pushMux.Lock()
	defer q.pushMux.Unlock()
	if q.data == nil {
		q.initInLock(DefaultCap)
	}
	if q.Full() { // 修复: 队列已满
		return 0, errMuxRingFull
	}
	availbale := int(q.Cap() - q.Len())
	if availbale > len(val) {
		availbale = len(val)
	}
	// 先更新tail，再写入数据,提高pop的并发性
	// 先增tail, 并发 pop 读到 tail,由于 push 还没完成写入数据，
	// pop中LoadAndDelete返回nil,false，所以 push 先增tail，再写入数据是安全的.
	tail := q.tail.Load()
	q.tail.Add(uint64(availbale))
	for i := 0; i < availbale; i++ {
		q.slot(tail + uint64(i)).store(val[i])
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
	if q.Empty() {
		return nil
	}
	availbale := q.Len()
	if availbale > count {
		availbale = count
	}
	head := q.head.Load()
	result := make([]T, 0, availbale)
	for i := 0; i < availbale; i++ {
		v, ok := q.slot(head + uint64(i)).LoadAndDelete()
		if !ok {
			break // 遇到未就绪数据，终止
		}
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
	return q.slot(head).load()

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
	return q.slot(tail - 1).load()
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
	if tail == head {
		return nil
	}

	var result = make([]T, 0, int(tail-head))
	for i := head; i < tail; i++ {
		v, ok := q.slot(i).load()
		if !ok {
			break // 遇到未就绪数据，终止
		}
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
		q.slot(i).delete()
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
	_ [8]byte
	// 是否被使用
	// 读操作必须先判断是否被使用，然后再读取
	// 写操作必须先写数据，然后才设置被使用
	use  atomic.Bool
	data T
}

func (l *muxEntry[T]) load() (val T, loaded bool) {
	loaded = l.use.Load()
	if loaded {
		val = l.data
	}
	return val, true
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
