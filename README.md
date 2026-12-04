# 方言地图 · 多粒度分组聚合查询引擎

为方言词典编纂组设计:一条查询里同时指定多组分组列(逐级上卷 ROLLUP、全组合 CUBE、显式组合、GROUPING SETS 可混写),引擎把所有组合组织成**最少数量的排序链**,排一次序扫一遍就级联算出链上所有粒度,结果按组合分发到不同去向。

## 运行

```bash
# 自测(固定种子数据 + 随机查询 vs 逐组合暴力比对, 生成 selftest_report.txt)
go test ./engine/ -v

# 网页(默认 30 万行, 种子 42)
go run ./cmd/dialectql -addr :8080 -rows 300000 -seed 42
# 打开 http://localhost:8080
```

## 查询语言

```sql
SELECT province, county, GROUPING_ID(province, county) AS gid2, COUNT(*) AS n, AVG(year) AS avg_year
FROM dialect
GROUP BY ROLLUP(province, county), CUBE(tone, age_group), (province, tone), GROUPING SETS ((county), ())
HAVING GROUPING(province) = 0 AND n >= 5
ORDER BY gid2 DESC, n ASC
DELIVER (province, county) TO 县汇总
DELIVER (province) TO 省汇总
```

- 分组项: `(a, b)` 显式组合(`()` 为总计)、`ROLLUP(...)` 逐级上卷、`CUBE(...)` 全组合、`GROUPING SETS (...)`;可任意混写,**同一组合写几次结果就出几份**。
- 聚合: `COUNT(*) / COUNT(c) / SUM / AVG / MIN / MAX`。
- 分组标识: 每个汇总行带按位编码的 `gid`(某列被汇总掉则对应 bit 为 1);`GROUPING(col)` 单列判断、`GROUPING_ID(c1, c2, ...)` 多列编码,可用于 SELECT / HAVING / ORDER BY。数据本身的 NULL 与"更粗粒度汇总产生的 NULL"由此区分(网页里分别显示为红色 `NULL` 与黄色 `(汇总)`)。
- `HAVING` 对汇总行逐行过滤,只影响命中的粒度,不影响其他粒度的计算。
- `DELIVER (列...) TO 名字` 把指定组合的输出发往对应去处,未匹配的进 `default`。

## 引擎设计

1. **展开**: ROLLUP/CUBE/GROUPING SETS 展开为组合实例序列,重复保留。
2. **从属关系化简**: 已知函数依赖(乡→县→市→省)下,`(county, city)` 与 `(county)` 等价;每个组合归一化后按**闭包**合并成计算单元,闭包相同的组合算一次、各自输出。
3. **最小链覆盖**: 两个单元能共用一次排序 ⟺ 闭包有包含关系(排序键取包含链上各级闭包的前缀)。把单元建成偏序集求最小链覆盖(Dilworth,二分图匹配),**链数 = 最少排序次数**。
4. **级联扫描**: 每条链排序一次,扫描时维护各级累计器;最细粒度分组一闭合就输出并向上合并(各层"本步处理行数"在网页计划里展示),粗粒度全部由细粒度结果再算,不回读原始数据。
5. **后处理**(HAVING → DELIVER 路由 → ORDER BY)与暴力对照共用同一份代码,被验证的只有分组计算路径。

## 自测

`engine/engine_test.go`:

- 固定种子 42 生成 3 万行带空值、带层级从属的数据;固定种子 43 随机生成 48 条查询(随机混写 ROLLUP/CUBE/GROUPING SETS/显式组合、随机重复、随机聚合、HAVING/ORDER BY/DELIVER)。
- 每条查询同时用链式引擎和**逐组合单独暴力计算**各跑一遍,所有去向的全部行(含 gid、空值形态)逐字节比对。
- 记录每条查询的组合数、单元数、排序次数、引擎/暴力处理行次与耗时,写入 `selftest_report.txt`。
- 另有展开计数、gid 编码、FD 化简、最小链数、重复组合、HAVING 粒度隔离、ORDER BY、空值区分等专项测试。

最近一次运行: 48 条随机查询全部一致;引擎处理 225.9 万行次 vs 暴力 825 万行次,减少 72.6%。
