package queue

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// New 返回一个无锁环形缓冲区队列。
func New(cap int) *LockFree {
	var q LockFree
	q.Init(cap)
	return &q
}

// LockFree 是一个无锁环形缓冲区队列的实现。
type LockFree struct {
	once sync.Once

	cap  uint64 // 队列实际容量
	mask uint64 // 2^n-1 > cap, 用于取模计算

	_    cacheLinePad
	tail atomic.Uint64 // 指向下次写入数据的位置 (tail & mod)
	_    cacheLinePad
	head atomic.Uint64 // 指向下次读取数据的位置 (head & mod)
	_    cacheLinePad

	// 环形缓冲区存储区。
	//
	// 容量为2^n，其中 n 是大于 cap 的最小正整数。
	//
	// tail == head+cap 表示队列已满，head == tail 表示队列为空。
	//
	// 槽位状态语义：
	//   - typ == nil: 槽位为空（可 Push，对 Pop 表示队列为空）
	//   - typ != nil: 槽位已占用（可 Pop，对 Push 表示队列已满）
	// 状态转换规则：
	//   - 只有 Push 能将槽位从 nil 变为非 nil
	//   - 只有 Pop 能将槽位从非 nil 变为 nil
	data []eface
}

// slot 返回指定位置的槽位。
func (q *LockFree) slot(i uint64) *eface {
	return &q.data[i&q.mask]
}

// Init 初始化队列,只执行一次。
// 如果 cap < 1 则使用默认容量 DefaultCap.如果 cap > MaxCap 则使用 MaxCap。
func (q *LockFree) Init(cap int) {
	q.lazyInit(cap)
}

func (q *LockFree) notInit() bool {
	return atomic.LoadUint64(&q.cap) == 0
}

func (q *LockFree) lazyInit(cap int) {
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

		q.data = make([]eface, mask+1)
		q.mask = mask
		q.cap = uint64(cap)
	})
}

// Cap 返回队列最大容量
func (q *LockFree) Cap() int {
	return int(q.cap)
}

// Len 返回队列元素个数
func (q *LockFree) Len() int {
	tail := q.tail.Load()
	head := q.head.Load()
	return int(tail - head)
}

// Empty 返回队列是否为空
func (q *LockFree) Empty() bool {
	return q.tail.Load() == q.head.Load()
}

// Full 返回队列是否已满
func (q *LockFree) Full() bool {
	return q.tail.Load() == q.head.Load()+q.cap
}

// Push 向队列尾部添加一个元素.
func (q *LockFree) Push(val any) bool {
	q.lazyInit(DefaultCap)
	var head, tail uint64
	var slot *eface
	for {
		tail = q.tail.Load()
		head = q.head.Load()
		if tail-head >= q.cap {
			return false // 队列已满。
		}
		slot = q.slot(tail)
		if atomic.LoadPointer(&slot.typ) == nil {
			if q.tail.CompareAndSwap(tail, tail+1) {
				break
			}
		}
		runtime.Gosched()
	}
	tmp := newEface(val)
	atomic.StorePointer(&slot.data, tmp.data)
	atomic.StorePointer(&slot.typ, tmp.typ)
	return true
}

// Pop 从队列取出队头元素.
func (q *LockFree) Pop() (val any, ok bool) {
	var head, tail uint64
	var slot *eface
	for {
		tail = q.tail.Load()
		head = q.head.Load()
		if head == tail {
			return nil, false // 队列为空。
		}
		slot = q.slot(head)
		if atomic.LoadPointer(&slot.typ) != nil {
			if q.head.CompareAndSwap(head, head+1) {
				break
			}
		}
		runtime.Gosched()
	}
	data := atomic.SwapPointer(&slot.data, nil)
	typ := atomic.SwapPointer(&slot.typ, nil)
	val = newAny(typ, data)
	return val, true
}

// BatchPush 向队列尾部添加多个元素.非全量写入时，返回实际写入的元素个数.
func (q *LockFree) BatchPush(vals ...any) (int, error) {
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
		slot := q.slot(tail + i)
		if atomic.LoadPointer(&slot.typ) != nil {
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
		tmp := newEface(vals[i])
		slot := q.slot(tail + i)
		atomic.StorePointer(&slot.data, tmp.data)
		atomic.StorePointer(&slot.typ, tmp.typ)
	}
	return int(num), nil
}

// PushAll 全量入队，推入所有vals
func (q *LockFree) PushAll(vals ...any) (int, error) {
	if len(vals) < 1 {
		return 0, nil
	}
	q.lazyInit(DefaultCap)

	tail := q.tail.Load()
	head := q.head.Load()
	// 计算队列中可用的槽位数
	available := int(q.cap - (tail - head))
	if available < 1 || available < len(vals) {
		return 0, errLockFreeFull // 队列已满。
	}
	num := uint64(len(vals))

	// 预检测所有槽位是否可用
	for i := uint64(0); i < num; i++ {
		slot := q.slot(tail + i)
		if atomic.LoadPointer(&slot.typ) != nil {
			return 0, errBatchCASFail
		}
	}

	// 尝试更新队列尾部位置
	newTail := tail + num
	if !q.tail.CompareAndSwap(tail, newTail) {
		return 0, errBatchCASFail
	}

	// 批量写入数据到队列
	for i := uint64(0); i < num; i++ {
		tmp := newEface(vals[i])
		slot := q.slot(tail + i)
		atomic.StorePointer(&slot.data, tmp.data)
		atomic.StorePointer(&slot.typ, tmp.typ)
	}
	return int(num), nil
}

// BatchPop 从队列取出队头多个元素.
// count是期望取出的元素个数，实际取出的元素个数可能小于count.
func (q *LockFree) BatchPop(count int) []any {
	if count < 1 || q.notInit() {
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
		slot := q.slot(head + i)
		if atomic.LoadPointer(&slot.typ) == nil {
			num = i
			break
		}
	}
	newHead := head + num
	if !q.head.CompareAndSwap(head, newHead) {
		return nil
	}

	result := make([]any, 0, num)
	for i := uint64(0); i < num; i++ {
		slot := q.slot(head + i)
		data := atomic.SwapPointer(&slot.data, nil)
		typ := atomic.SwapPointer(&slot.typ, nil)
		result = append(result, newAny(typ, data))
	}
	return result
}

// Head 返回队列头元素，不删除.
func (q *LockFree) Head() (val any, ok bool) {
	for {
		tail := q.tail.Load()
		head := q.head.Load()
		if head == tail {
			return nil, false // 队列为空。
		}
		slot := q.slot(head)
		typ := atomic.LoadPointer(&slot.typ)
		data := atomic.LoadPointer(&slot.data)
		if typ == nil {
			runtime.Gosched()
			continue
		}
		val := newAny(typ, data)
		newHead := q.head.Load()
		if newHead != head {
			continue
		}
		return val, true
	}
}

// Head 返回队列尾部元素，不删除.
func (q *LockFree) Tail() (val any, ok bool) {
	for {
		tail := q.tail.Load()
		head := q.head.Load()
		if head == tail {
			return nil, false // 队列为空。
		}
		// tail-1，前面push之后tail=tail+1增加了，这里的实际地址是tail-1
		slot := q.slot(tail - 1)
		typ := atomic.LoadPointer(&slot.typ)
		data := atomic.LoadPointer(&slot.data)
		if typ == nil {
			runtime.Gosched()
			continue
		}
		val := newAny(typ, data)
		newTail := q.tail.Load()
		if newTail != tail {
			continue
		}
		return val, true
	}
}

// All 返回队列所有元素快照，遇到并发读写未完成写入数据则返回，仅用于测试。
func (q *LockFree) All() []any {
	for {
		tail := q.tail.Load()
		head := q.head.Load()
		if head == tail {
			return nil // 队列为空。
		}
		result := make([]any, 0, tail-head)

		for i := head; i < tail; i++ {
			slot := q.slot(i)
			typ := atomic.LoadPointer(&slot.typ)
			data := atomic.LoadPointer(&slot.data)
			if typ == nil {
				// 并发写入未完成，终止
				break
			}
			result = append(result, newAny(typ, data))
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
func (q *LockFree) Clean() {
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
			slot := q.slot(i - 1)
			if atomic.LoadPointer(&slot.typ) == nil {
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
	for i := head; i < tail; i++ {
		slot := q.slot(i)
		atomic.StorePointer(&slot.data, nil)
		atomic.StorePointer(&slot.typ, nil)
	}
}
