package queue

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// NewType 创建一个无锁环形缓冲区队列。
func NewType[T any](cap int) *Type[T] {
	var q Type[T]
	q.Init(cap)
	return &q
}

type typeEntry[T any] struct {
	_ [8]byte // 独占缓存行，避免伪共享
	// pos 是一个递增值
	// 初始化时，给每个 typeEntry 编号，从0开始，直到 mark+1
	// push时，先检测 pos == tail，再 CAS(tail+1)预约该位置
	// 预约成功后，写入数据，最后通过pos = tail+1 发布
	// pop时，先检测 pos == head+1,（+1是因为push写入把pos+1发布），
	// 再 CAS(head+1)预约该位置，取出数据，
	// 最后通过 pos = head+mark+1 发布,(+mark+1是下一轮push时tail==pos位置)
	//
	// 假设已经初始化队列cap=4，{{0,0},{1,0},{2,0},{3,0}}
	// 第 1 次 push(10):
	// pos变化：[0,1,2,3] -> [1,1,2,3],
	// 队列为：{{1,10},{1,0},{2,0},{3,0}}，head=0,tail=1
	// 第 2 次 push(20):
	// pos变化：[1,1,2,3] -> [1,2,2,3]
	// 队列为：{{1,10},{2,20},{2,0},{3,0}}，head=0,tail=2
	// 第 3 次 pop:
	// pos变化：[1,2,2,3] -> [4,2,2,3]
	// 队列为：{{4,0},{2,20},{2,0},{3,0}}，head=1,tail=2
	// 第 4 次 push(30):
	// pos变化：[4,2,2,3] -> [4,2,3,3]
	// 队列为：{{4,0},{2,30},{3,30},{3,0}}，head=1,tail=3
	// 第 5 次 pop:
	// pos变化：[4,2,3,3] -> [4,5,3,3]
	// 队列为：{{4,0},{5,0},{3,30},{3,0}}，head=2,tail=3
	pos   atomic.Uint64
	value T
}

func (q *typeEntry[T]) getPos() uint64 {
	return q.pos.Load()
}

func (q *typeEntry[T]) posEqual(pos uint64) bool {
	return q.pos.Load() == pos
}

// 统一储存，先存值，再存pos
func (q *typeEntry[T]) store(pos uint64, value T) {
	q.value = value
	q.pos.Store(pos)
}

// Type[T] 是一个无锁环形缓冲区队列的泛式实现。
// 采用了双指针（tail, head）+ 环形缓冲区的方式实现。
// 使用版本号（pos）来确保数据的一致性。
type Type[T any] struct {
	once sync.Once

	cap  uint64 // 队列实际容量
	mask uint64 // 2^n-1 > cap, 用于取模计算

	// 独占缓存行，避免伪共享
	_    cacheLinePad
	tail atomic.Uint64 // 指向下次写入数据的位置 (tail & mask)
	_    cacheLinePad
	head atomic.Uint64 // 指向下次读取数据的位置 (head & mask)
	_    cacheLinePad

	// 环形缓冲区存储区。
	//
	// 容量为2^n，其中 n 是大于 cap 的最小正整数。
	//
	// tail == head+cap 表示队列已满，head == tail 表示队列为空。
	//
	// 槽位状态语义：
	//   - tail == e.pos: 槽位为空（可 Push，对 Pop 表示队列为空）
	//   - head+1 == e.pos: 槽位已占用（可 Pop，对 Push 表示队列已满）
	// 状态转换规则：
	//   - 只有 Push 能将槽位从 e.pos 变为 e.pos+1
	//   - 只有 Pop 能将槽位从 e.pos+1 变为 e.pos+(mark+1)
	entries []typeEntry[T]
}

func (q *Type[T]) slot(pos uint64) *typeEntry[T] {
	return &q.entries[pos&q.mask]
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
		// 给每个entry编号，从0开始，直到 mask+1
		for i := range q.entries {
			q.entries[i].pos.Store(uint64(i))
		}
		q.cap = uint64(cap)
	})
}

// Len 返回队列中元素个数.
func (q *Type[T]) Len() int {
	tail := q.tail.Load()
	head := q.head.Load()
	return int(tail - head)
}

// Cap 返回队列容量.
func (q *Type[T]) Cap() int {
	return int(q.cap)
}

// Empty 返回队列是否为空.
func (q *Type[T]) Empty() bool {
	return q.tail.Load() == q.head.Load()
}

// Full 返回队列是否已满.
func (q *Type[T]) Full() bool {
	return q.tail.Load()-q.head.Load() >= q.cap
}

// Push 向队列尾部添加一个元素.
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
		slot = q.slot(tail)
		if slot.posEqual(tail) {
			if q.tail.CompareAndSwap(tail, tail+1) {
				break
			}
		}
		// 槽位不可以，让出时间片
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
	slot.store(tail+1, val)
	// slot.value = val
	// slot.pos.Store(tail + 1)
	return true
}

// Pop 从队列取出队头元素.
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
		slot = q.slot(head)
		if slot.posEqual(head + 1) {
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
	slot.store(head+q.mask+1, zero)
	// slot.value = zero
	// slot.pos.Store(head + q.mask + 1)
	return val, true
}

// BatchPush 向队列尾部添加多个元素.非全量写入时，返回实际写入的元素个数.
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
	num := uint64(available)
	for i := uint64(0); i < num; i++ {
		curPos := tail + i
		slot := q.slot(curPos)
		if !slot.posEqual(curPos) {
			num = i
			break
		}
	}

	// 尝试更新队列尾部位置
	newTail := tail + num
	if !q.tail.CompareAndSwap(tail, newTail) {
		return 0, errBatchCASFail
	}

	// 批量写入数据到队列
	for i := uint64(0); i < num; i++ {
		curPos := tail + i
		slot := q.slot(curPos)
		slot.store(curPos+1, vals[i])
		// slot.value = vals[i]
		// slot.pos.Store(curPos + 1)
	}
	return int(num), nil
}

// BatchPop 从队列取出队头多个元素.
// count是期望取出的元素个数，实际取出的元素个数可能小于count.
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
	num := uint64(available)
	for i := uint64(0); i < num; i++ {
		curPos := head + i
		slot := q.slot(curPos)
		if !slot.posEqual(curPos + 1) {
			num = i
			break
		}
	}
	newHead := head + num
	if !q.head.CompareAndSwap(head, newHead) {
		return nil
	}

	result := make([]T, num)
	var zero T
	for i := uint64(0); i < num; i++ {
		curPos := head + i
		slot := q.slot(curPos)
		result[i] = slot.value
		slot.store(curPos+q.mask+1, zero)
		// slot.value = zero
		// slot.pos.Store(curPos + q.mask + 1)
	}
	return result
}

// Head 返回队列头元素，不删除.
func (q *Type[T]) Head() (val T, ok bool) {
	tail := q.tail.Load()
	head := q.head.Load()
	if head == tail {
		var zero T
		return zero, false // 队列为空。
	}
	slot := q.slot(head)
	if slot.getPos() == head+1 {
		return slot.value, true
	}
	var zero T
	return zero, false
}

// Tail 返回队列尾元素，不删除.
func (q *Type[T]) Tail() (val T, ok bool) {
	tail := q.tail.Load()
	head := q.head.Load()
	if head == tail {
		var zero T
		return zero, false // 队列为空。
	}
	lastPos := tail - 1
	slot := q.slot(lastPos)
	if slot.getPos() == lastPos+1 {
		return slot.value, true
	}
	var zero T
	return zero, false
}

// All 返回队列所有元素，并发读写影响性能,仅用于测试。
func (q *Type[T]) All() []T {
	for {
		tail := q.tail.Load()
		head := q.head.Load()
		if head == tail {
			return nil // 队列为空。
		}
		result := make([]T, 0, tail-head)
		for i := head; i < tail; i++ {
			slot := q.slot(i)
			if slot.getPos() != i+1 {
				// 并发写入未完成，终止
				break
			}
			result = append(result, slot.value)
		}
		// 如果头部或者尾部已改变，则说明并发读写，重新获取
		newHead, newTail := q.head.Load(), q.tail.Load()
		if newHead != head || newTail != tail {
			continue
		}
		return result
	}
}

// Clean 清空队列。
func (q *Type[T]) Clean() {
	var head, tail uint64
	for {
		tail = q.tail.Load()
		head = q.head.Load()
		if tail == head {
			return // 队列为空。
		}
		needContinue := false
		// uint64是无符号整数必定>=0,如果head==0,i>=head恒成立不会退出循环。
		// 所以下标i从tail开始,读取slot要i-1
		for i := tail; i > head; i-- {
			// for i := head; i < tail; i++ {
			if !q.slot(i - 1).posEqual(i) {
				needContinue = true
				break
			}
		}
		if needContinue {
			continue
		}
		if q.head.CompareAndSwap(head, tail) {
			break
		}
	}
	var zero T
	for i := head; i < tail; i++ {
		slot := q.slot(i)
		slot.store(i+q.mask+1, zero)
	}
}
