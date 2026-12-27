# 队列与环形队列说明文档

## 1. 队列

### 1.1 概念说明

队列是一种特殊的**线性表**，遵循**先进先出**（First In First Out, 简称 FIFO）的原则。
它只允许在表的前端（`front`）进行删除操作，称为**出队**；在表的后端（`rear`）进行插入操作，称为**入队**。

### 1.2 核心操作

* `enqueue(item)`: 入队，将元素添加到队列尾部。
* `dequeue()`: 出队，移除并返回队列头部的元素。
* `is_empty()`: 判断队列是否为空。
* `size()`: 返回队列中元素的数量。

### 1.3 应用场景

* **任务调度**：操作系统中的进程调度、打印机的打印任务队列。
* **消息处理**：消息中间件（如RabbitMQ、Kafka）中的消息缓存。
* **广度优先搜索 (BFS)**：图和树算法中用于暂存待访问的节点。

> **注意**：在部分语言（如Python）中使用普通数组实现的队列，出队操作的时间复杂度为 $O(n)$，因为需要移动后续所有元素。在需要高性能的场景下，通常推荐使用双向队列（如 `collections.deque`）来保证 $O(1)$ 的时间复杂度。

---

## 2. 环形队列

### 2.1 概念说明

环形队列是队列的一种**顺序存储结构**，它把队列在逻辑上视为一个环，物理上依然是定长的数组。
在普通数组实现的队列中，出队操作会导致数组头部空间闲置，当尾指针到达数组末尾时，即使前方有空位也无法继续入队（即“假溢出”）。**环形队列通过取模运算（%）复用了这些闲置空间**，解决了假溢出问题。

### 2.2 核心设计

* **固定容量**：初始化时分配固定大小的数组 `capacity`。
* **头尾指针**：
  * `front`: 指向队列的第一个元素。
  * `rear`: 指向队列最后一个元素的下一个位置（为了区分空队和满队）。
* **状态判断**：
  * **队空条件**：`front == rear`
  * **队满条件**：`(rear + 1) % capacity == front` （牺牲一个存储单元来区分空和满）
  * **元素数量**：`(rear - front + capacity) % capacity`

### 2.3 应用场景

* **资源池管理**：如数据库连接池、线程池中的任务排队。
* **数据流缓冲**：音视频播放器中的数据缓冲区、串口通信数据接收。
* **日志系统**：循环覆盖旧日志的环形缓冲区。

---

## 3. 对比总结


| 特性           | 普通队列                                       | 环形队列                                 |
| :------------- | :--------------------------------------------- | :--------------------------------------- |
| **底层实现**   | 链表或动态数组                                 | 固定长度数组                             |
| **空间利用率** | 链表无限制；数组存在“假溢出”                 | 极高，内存空间循环复用                   |
| **内存分配**   | 链表需动态分配释放；数组可能需扩容             | 初始化时一次性分配，无运行时内存分配开销 |
| **时间复杂度** | 入队$O(1)$，出队 $O(1)$ (链表) / $O(n)$ (数组) | 入队$O(1)$，出队 $O(1)$                  |
| **适用场景**   | 数据量未知、需要无限增长的场景                 | 内存受限、高频读写、需要固定缓冲区的场景 |

## 4. 测试

```
cpu: Intel(R) N150
BenchmarkPushCapSmall_LockFree-4             	12400906	        91.43 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapMedium_LockFree-4            	12901837	        91.68 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapLarge_LockFree-4             	12617301	        92.57 ns/op	       7 B/op	       0 allocs/op
BenchmarkPush1Goroutine_LockFree-4           	24324646	        41.41 ns/op	       7 B/op	       0 allocs/op
BenchmarkPop1Goroutine_LockFree-4            	53714510	        22.39 ns/op	       0 B/op	       0 allocs/op
BenchmarkPushPop1Goroutine_LockFree-4        	22551723	        50.96 ns/op	       7 B/op	       0 allocs/op
BenchmarkProducerConsumer_LockFree-4         	11789658	       103.8 ns/op	       8 B/op	       1 allocs/op
BenchmarkMultiProducerConsumer_LockFree-4    	 6969956	       167.6 ns/op	       7 B/op	       0 allocs/op
BenchmarkHead_LockFree-4                     	23064110	        51.84 ns/op	       0 B/op	       0 allocs/op
BenchmarkTail_LockFree-4                     	21549607	        56.38 ns/op	       0 B/op	       0 allocs/op
BenchmarkPushCapSmall_testQueue-4            	10833500	       110.4 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapMedium_testQueue-4           	10822053	       109.7 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapLarge_testQueue-4            	10584645	       112.5 ns/op	       7 B/op	       0 allocs/op
BenchmarkPush1Goroutine_testQueue-4          	44738331	        26.71 ns/op	       7 B/op	       0 allocs/op
BenchmarkPop1Goroutine_testQueue-4           	72599545	        16.55 ns/op	       0 B/op	       0 allocs/op
BenchmarkPushPop1Goroutine_testQueue-4       	29588920	        40.00 ns/op	       7 B/op	       0 allocs/op
BenchmarkProducerConsumer_testQueue-4        	 7640978	       137.2 ns/op	       8 B/op	       1 allocs/op
BenchmarkMultiProducerConsumer_testQueue-4   	 5759338	       210.0 ns/op	       7 B/op	       0 allocs/op
BenchmarkHead_testQueue-4                    	21185792	        57.34 ns/op	       0 B/op	       0 allocs/op
BenchmarkTail_testQueue-4                    	23496330	        51.51 ns/op	       0 B/op	       0 allocs/op
BenchmarkPushCapSmall_MuxRing-4              	 7751680	       158.6 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapMedium_MuxRing-4             	 7732531	       158.7 ns/op	       7 B/op	       0 allocs/op
BenchmarkPushCapLarge_MuxRing-4              	 7950768	       156.1 ns/op	       7 B/op	       0 allocs/op
BenchmarkPush1Goroutine_MuxRing-4            	31013254	        47.36 ns/op	       7 B/op	       0 allocs/op
BenchmarkPop1Goroutine_MuxRing-4             	27687956	        43.41 ns/op	       0 B/op	       0 allocs/op
BenchmarkPushPop1Goroutine_MuxRing-4         	15127050	        77.35 ns/op	       7 B/op	       0 allocs/op
BenchmarkProducerConsumer_MuxRing-4          	 4123518	       296.0 ns/op	       8 B/op	       1 allocs/op
BenchmarkMultiProducerConsumer_MuxRing-4     	 4463695	       267.9 ns/op	       7 B/op	       0 allocs/op
BenchmarkHead_MuxRing-4                      	 8374971	       142.5 ns/op	       0 B/op	       0 allocs/op
BenchmarkTail_MuxRing-4                      	 7899106	       151.7 ns/op	       0 B/op	       0 allocs/op
```
