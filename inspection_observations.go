package main

import "time"

// 来源时间参与去重，Usage 与 Capacity 使用该指标的相同单位。
type metricAlertInput struct {
	ClusterID                                     int64
	Kind, Namespace, Name, UID, Container, Metric string
	At                                            time.Time
	Usage, Capacity                               float64
}

// 只使用能够确定归属的对象状态和事件。同名对象重建后使用新的 UID。
type conditionAlertInput struct {
	ClusterID                  int64
	Kind, Namespace, Name, UID string
	Rule, Summary              string
	At                         time.Time
	Failing                    bool
	Delay                      time.Duration
	Evidence                   []overviewEvent
}
