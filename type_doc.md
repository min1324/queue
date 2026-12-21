# Go 泛型无锁环形队列说明文档

## 1. 概述

本模块实现了一个基于泛型的高性能**无锁环形缓冲区队列**。它采用了双指针（`tail`, `head`）配合版本号（`pos`）的机制，在多协程并发环境下实现了无等待的安全读写。

该实现具备以下核心特性：

* **完全无锁**：基于 CPU 的 CAS (Compare-And-Swap) 原子指令实现，无互斥锁开销。
* **泛型支持**：支持任意 Go 数据类型 `T`。
* **防止伪共享**：通过 `cacheLinePad` 填充缓存行，避免多核 CPU 间的缓存失效，提升并发性能。
* **批量操作**：提供 `BatchPush` 和 `BatchPop` 接口，减少 CAS 指令频率，提升吞吐量。
* **内存复用**：底层基于定长数组实现，Pop 操作会清空槽位引用，协助 GC。

---

## 2. 核心设计原理

### 2.1 数据结构与槽位状态

队列底层由一个长度为 $2^n$ 的定长切片 `entries` 构成。每个槽位 `typeEntry` 包含两个字段：

* `pos`: 原子递增的版本号，用于标记当前槽位的状态。
* `value`: 实际存储的数据。

**状态语义与转换规则**：

* **槽位为空（可 Push）**：当 `tail == e.pos` 时，表示该槽位可被 Push 预约。
* **槽位已占用（可 Pop）**：当 `head+1 == e.pos` 时，表示数据已写入，可被 Pop 预约。
* **状态转换**：
  * **Push 操作**：将槽位 `pos` 从当前值变为 `pos+1`（即 `tail+1`），发布数据。
  * **Pop 操作**：将槽位 `pos` 变为 `pos+(mark+1)`（即 `head+mask+1`），释放槽位并准备迎接下一轮写入。

### 2.2 防止伪共享

在多核架构中，如果 `head` 和 `tail` 指针位于同一个 CPU 缓存行中，一个核心修改 `head` 会导致另一个核心的缓存行失效，从而严重影响性能。本实现通过插入 `_ cacheLinePad` 将 `tail` 和 `head` 强制隔离到不同的缓存行中。

---

## 3. API 接口说明

### 3.1 初始化与基本属性

#### `NewType[T any](cap%20int) *Type[T]`

创建并初始化一个指定容量的无锁队列实例。

* **参数**：`cap` - 期望的队列容量。若小于 1 则使用默认值，大于最大值则截断。底层实际分配的数组长度为大于 `cap` 的最小 $2^n$。
* **返回值**：泛型队列指针。

#### `Init(cap int)` / `lazyInit(cap int)`

懒初始化队列。使用 `sync.Once` 保证并发安全且只执行一次。

#### `Len() int`

获取当前队列中的元素个数。计算方式：`tail - head`。

#### `Cap() int`

获取队列的设计容量。

#### `Empty() bool`

判断队列是否为空。条件：`tail == head`。

#### `Full() bool`

判断队列是否已满。条件：`tail == head + cap`。

---

### 3.2 单元素读写

#### `Push(val T) bool`

向队列尾部添加一个元素。

* **逻辑**：
  1. 循环加载 `tail` 和 `head`，判断是否已满。
  2. 定位槽位，检查 `slotPos == tail`。
  3. 使用 CAS 抢占槽位：`q.tail.CompareAndSwap(tail, tail+1)`。
  4. 抢占成功后写入数据 `slot.value = val`，并通过 `slot.pos.Store(tail + 1)` 发布数据。
  5. 若抢占失败或状态不符，调用 `runtime.Gosched()` 让出时间片后重试。
* **返回值**：成功返回 `true`，队列已满返回 `false`。

#### `Pop() (val T, ok bool)`

从队列头部取出一个元素。

* **逻辑**：
  1. 循环加载 `tail` 和 `head`，判断是否为空。
  2. 定位槽位，检查 `slotPos == head+1`。
  3. 使用 CAS 抢占槽位：`q.head.CompareAndSwap(head, head+1)`。
  4. 抢占成功后读取数据，清空槽位引用（`slot.value = zero` 防止内存泄漏），并更新 `pos` 为 `head + mask + 1` 释放槽位。
* **返回值**：成功返回元素和 `true`，队列为空返回零值和 `false`。

---

### 3.3 批量读写

#### `BatchPush(vals ...T) (n int, err error)`

向队列批量写入元素。

* **逻辑**：
  1. 计算可用空间 `available`。
  2. 预检测连续的 `available` 个槽位是否都处于可写状态（`slot.pos == curPos`）。
  3. 尝试一次性 CAS 移动 `tail` 指针：`q.tail.CompareAndSwap(tail, newTail)`。
  4. CAS 成功后，遍历写入数据并发布。
* **返回值**：实际写入数量 `n`；若队列满返回错误 `errLockFreeFull`，若并发抢占失败返回 `errBatchCASFail`。

#### `BatchPop(count int) []T`

从队列批量读取元素。

* **逻辑**：
  1. 计算可读取数量 `available`（不超过期望的 `count`）。
  2. 预检测连续的 `available` 个槽位是否都处于可读状态（`slot.pos == curPos+1`）。
  3. 尝试一次性 CAS 移动 `head` 指针：`q.head.CompareAndSwap(head, newHead)`。
  4. CAS 成功后，遍历读取数据、清空槽位并更新 `pos` 释放空间。
* **返回值**：包含读取元素的切片；若为空或抢占失败返回 `nil`。

---

### 3.4 查看与清理

#### `Head() (val T, ok bool)`

返回队列头部元素，但不删除。仅当槽位状态为 `head+1` 时有效。

#### `Tail() (val T, ok bool)`

返回队列尾部元素，但不删除。计算 `lastPos = tail - 1`，检查其状态是否为 `lastPos+1`。

#### `All() []T`

获取队列所有元素快照。

* **逻辑**：采用乐观读策略。先记录 `head` 和 `tail`，遍历读取数据。读取完毕后再次检查 `head` 和 `tail` 是否发生变化，若变化则说明发生并发读写，重试整个过程。

#### `Clean()`

清空队列。

* **逻辑**：通过 CAS 将 `head` 直接跃迁至 `tail` 位置，随后遍历区间内的槽位清空数据并重置 `pos` 状态。

---

## 4. 并发安全性分析

1. **无死锁与饥饿**：所有操作均基于自旋和 CAS，没有互斥等待，不会产生死锁。在极高并发下，个别协程可能会多次重试，但通过 `runtime.Gosched()` 主动让出 CPU，降低了饥饿风险。
2. **ABA 问题规避**：通过单调递增的 `head` 和 `tail` 指针（而不是直接使用数组索引），结合槽位的 `pos` 版本号双重校验，有效避免了 ABA 问题。
3. **数据一致性**：只有当数据完全写入槽位后，`slot.pos` 才会被更新（发布）。消费者通过检查 `slot.pos` 来确保读取到的数据是完整的。
