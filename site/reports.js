window.OPS_REPORTS = {
  "errors": {
    "source": "模拟数据 errors",
    "planner": "离线规则",
    "service": "checkout-api",
    "window": "2026-01-08T11:30:00+08:00 ～ 2026-01-08T11:45:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 310,
          "p95_ms": 185,
          "previous_p95_ms": 160,
          "requests": 2000
        },
        "signals": [
          "5xx 比例偏高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 38,
          "memory_pct": 62
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 0,
          "upstream_errors": 295
        },
        "signals": [
          "上游请求报错"
        ]
      },
      {
        "tool": "network",
        "values": {
          "egress_mbps": 120,
          "limit_mbps": 1000,
          "loss_pct": 0,
          "rtt_ms": 12
        }
      }
    ],
    "findings": [
      {
        "hypothesis": "上游依赖可能影响当前请求",
        "sources": [
          "logs"
        ],
        "verify": "用同一批请求的追踪编号对照上游状态码与耗时。"
      }
    ]
  },
  "linux-disk": {
    "source": "模拟数据 linux-disk",
    "planner": "离线规则",
    "service": "media-api",
    "window": "2026-01-08T19:00:00+08:00 ～ 2026-01-08T19:01:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 2,
          "p95_ms": 3000,
          "previous_p95_ms": 120,
          "requests": 1000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 20,
          "memory_pct": 58
        }
      },
      {
        "tool": "linux",
        "values": {
          "cpu_cores": 4,
          "cpu_some_pct": 2,
          "disk_await_ms": 85,
          "io_some_pct": 35,
          "load1_x100": 850,
          "memory_some_pct": 1
        },
        "signals": [
          "1 分钟负载达到或超过逻辑 CPU 数",
          "I/O 压力升高",
          "设备平均 I/O 耗时偏高"
        ]
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 0,
          "upstream_errors": 0
        }
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 25,
          "wait_ms": 4
        }
      },
      {
        "tool": "sql",
        "values": {
          "count": 2,
          "max_ms": 550,
          "previous_count": 2
        }
      },
      {
        "tool": "network",
        "values": {
          "egress_mbps": 120,
          "limit_mbps": 1000,
          "loss_pct": 0,
          "rtt_ms": 12
        }
      }
    ],
    "findings": [
      {
        "hypothesis": "1 分钟负载达到或超过逻辑 CPU 数、I/O 压力升高、设备平均 I/O 耗时偏高",
        "sources": [
          "linux"
        ],
        "verify": "对齐慢请求的读写时段与目标设备的队列和耗时，确认发起 I/O 的进程。"
      }
    ]
  },
  "linux-net": {
    "source": "模拟数据 linux-net",
    "planner": "离线规则",
    "service": "media-api",
    "window": "2026-01-08T19:00:00+08:00 ～ 2026-01-08T19:01:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 2,
          "p95_ms": 3000,
          "previous_p95_ms": 120,
          "requests": 1000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 20,
          "memory_pct": 58
        }
      },
      {
        "tool": "linux",
        "values": {
          "cpu_cores": 4,
          "cpu_some_pct": 2,
          "disk_await_ms": 3,
          "io_some_pct": 1,
          "load1_x100": 150,
          "memory_some_pct": 1
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 0,
          "upstream_errors": 0
        }
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 25,
          "wait_ms": 4
        }
      },
      {
        "tool": "sql",
        "values": {
          "count": 2,
          "max_ms": 550,
          "previous_count": 2
        }
      },
      {
        "tool": "network",
        "values": {
          "egress_mbps": 975,
          "limit_mbps": 1000,
          "loss_pct": 3,
          "rtt_ms": 210
        },
        "signals": [
          "出口接近上限",
          "观测到丢包"
        ]
      }
    ],
    "findings": [
      {
        "hypothesis": "网络路径存在异常信号",
        "sources": [
          "network"
        ],
        "verify": "对比两端带宽、丢包和重传的时间曲线，区分链路异常与出口容量限制。"
      }
    ]
  },
  "missing": {
    "source": "模拟数据 missing",
    "planner": "离线规则",
    "service": "catalog-api",
    "window": "2026-01-08T15:00:00+08:00 ～ 2026-01-08T15:10:00+08:00",
    "status": "证据不完整，请先补齐同一时间窗的数据",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 5,
          "p95_ms": 1950,
          "previous_p95_ms": 160,
          "requests": 1000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 42,
          "memory_pct": 50
        }
      },
      {
        "tool": "logs",
        "missing": true
      },
      {
        "tool": "db",
        "missing": true
      },
      {
        "tool": "sql",
        "missing": true
      }
    ],
    "missing": [
      "logs",
      "db",
      "sql"
    ]
  },
  "mq": {
    "source": "模拟数据 mq",
    "planner": "离线规则",
    "service": "billing-consumer",
    "window": "2026-01-08T09:00:00+08:00 ～ 2026-01-08T09:05:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "mq",
        "values": {
          "in_per_s": 500,
          "lag": 90050,
          "out_per_s": 200,
          "previous_lag": 50
        },
        "signals": [
          "积压增长",
          "生产快于消费"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 40,
          "memory_pct": 64
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 130,
          "pool_timeouts": 0,
          "upstream_errors": 0
        },
        "signals": [
          "消费者报错"
        ]
      }
    ],
    "findings": [
      {
        "hypothesis": "消费速率低于生产速率，队列积压增长",
        "sources": [
          "mq"
        ],
        "verify": "分区对比积压量和消费耗时，检查消费者在线数与重试。"
      },
      {
        "hypothesis": "消费失败可能拖慢处理",
        "sources": [
          "logs"
        ],
        "verify": "检查失败类型、重试次数和下游耗时。"
      }
    ]
  },
  "mysql-lock": {
    "source": "模拟数据 mysql-lock",
    "planner": "离线规则",
    "service": "orders-api",
    "window": "2026-01-08T18:00:00+08:00 ～ 2026-01-08T18:15:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 35,
          "p95_ms": 3200,
          "previous_p95_ms": 120,
          "requests": 10000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 32,
          "memory_pct": 56
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 0,
          "upstream_errors": 0
        }
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 32,
          "wait_ms": 8
        }
      },
      {
        "tool": "sql",
        "values": {
          "count": 156,
          "max_ms": 2750,
          "previous_count": 3
        },
        "signals": [
          "慢 SQL 增多"
        ]
      },
      {
        "tool": "mysql",
        "values": {
          "lock_waiters": 8,
          "max_lock_wait_ms": 2200,
          "oldest_trx_ms": 120000
        },
        "signals": [
          "发现长事务",
          "锁等待时间较长"
        ]
      }
    ],
    "findings": [
      {
        "hypothesis": "慢 SQL 数量增加，需核实是否涉及异常请求",
        "sources": [
          "sql"
        ],
        "verify": "按请求追踪编号定位 SQL 指纹，对比调用次数与单次耗时。"
      },
      {
        "hypothesis": "发现长事务、锁等待时间较长",
        "sources": [
          "mysql"
        ],
        "verify": "核对事务开始时间和提交边界，检查是否在事务内等待外部调用。比对等锁事务与阻塞事务的 ID，核实慢请求是否在等待链上。"
      }
    ]
  },
  "mysql-pool": {
    "source": "模拟数据 mysql-pool",
    "planner": "离线规则",
    "service": "orders-api",
    "window": "2026-01-08T18:00:00+08:00 ～ 2026-01-08T18:15:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 35,
          "p95_ms": 3200,
          "previous_p95_ms": 120,
          "requests": 10000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 32,
          "memory_pct": 56
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 86,
          "upstream_errors": 0
        },
        "signals": [
          "等待连接超时"
        ]
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 100,
          "wait_ms": 1450
        },
        "signals": [
          "采样时连接池已满",
          "连接池等待"
        ]
      },
      {
        "tool": "sql",
        "values": {
          "count": 3,
          "max_ms": 650,
          "previous_count": 3
        }
      },
      {
        "tool": "mysql",
        "values": {
          "lock_waiters": 0,
          "max_lock_wait_ms": 0,
          "oldest_trx_ms": 800
        }
      }
    ],
    "findings": [
      {
        "hypothesis": "采样时连接池已满，窗口内存在连接等待压力",
        "sources": [
          "db"
        ],
        "verify": "按请求对齐取连接耗时和连接占用时长，检查事务边界、连接释放和并发峰值。"
      }
    ]
  },
  "network": {
    "source": "模拟数据 network",
    "planner": "离线规则",
    "service": "media-api",
    "window": "2026-01-08T20:00:00+08:00 ～ 2026-01-08T20:15:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "network",
        "values": {
          "egress_mbps": 975,
          "limit_mbps": 1000,
          "loss_pct": 3,
          "rtt_ms": 210
        },
        "signals": [
          "出口接近上限",
          "观测到丢包"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 22,
          "memory_pct": 45
        }
      }
    ],
    "findings": [
      {
        "hypothesis": "网络路径存在异常信号",
        "sources": [
          "network"
        ],
        "verify": "对比两端带宽、丢包和重传的时间曲线，区分链路异常与出口容量限制。"
      }
    ]
  },
  "quiet": {
    "source": "模拟数据 quiet",
    "planner": "离线规则",
    "service": "catalog-api",
    "window": "2026-01-08T16:00:00+08:00 ～ 2026-01-08T16:10:00+08:00",
    "status": "入口指标未触发演示阈值，尚未排查其他环节",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 1,
          "p95_ms": 145,
          "previous_p95_ms": 130,
          "requests": 1000
        }
      }
    ]
  },
  "redis": {
    "source": "模拟数据 redis",
    "planner": "离线规则",
    "service": "catalog-api",
    "window": "2026-01-08T17:00:00+08:00 ～ 2026-01-08T17:15:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 4,
          "p95_ms": 1800,
          "previous_p95_ms": 120,
          "requests": 10000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 32,
          "memory_pct": 56
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 0,
          "upstream_errors": 0
        }
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 32,
          "wait_ms": 8
        }
      },
      {
        "tool": "sql",
        "values": {
          "count": 3,
          "max_ms": 600,
          "previous_count": 3
        }
      },
      {
        "tool": "redis",
        "values": {
          "connected_clients": 500,
          "hit_rate_pct": 60,
          "memory_pct": 95
        },
        "signals": [
          "Redis 内存使用率高",
          "Redis 缓存命中率低"
        ]
      }
    ],
    "findings": [
      {
        "hypothesis": "Redis 内存使用率高、Redis 缓存命中率低",
        "sources": [
          "redis"
        ],
        "verify": "核对内存预算和同窗的键淘汰量。对照同窗的缓存未命中次数与数据库请求量，再查慢请求的回源耗时。"
      }
    ]
  },
  "slow": {
    "source": "模拟数据 slow",
    "planner": "离线规则",
    "service": "orders-api",
    "window": "2026-01-08T14:00:00+08:00 ～ 2026-01-08T14:15:00+08:00",
    "status": "发现排查线索，根因尚未确认",
    "evidence": [
      {
        "tool": "api",
        "values": {
          "errors_5xx": 35,
          "p95_ms": 3200,
          "previous_p95_ms": 120,
          "requests": 10000
        },
        "signals": [
          "延迟升高"
        ]
      },
      {
        "tool": "host",
        "values": {
          "cpu_pct": 32,
          "memory_pct": 56
        }
      },
      {
        "tool": "logs",
        "values": {
          "consumer_errors": 0,
          "pool_timeouts": 86,
          "upstream_errors": 0
        },
        "signals": [
          "等待连接超时"
        ]
      },
      {
        "tool": "db",
        "values": {
          "capacity": 100,
          "in_use": 98,
          "wait_ms": 1450
        },
        "signals": [
          "连接池等待"
        ]
      },
      {
        "tool": "sql",
        "values": {
          "count": 156,
          "max_ms": 2750,
          "previous_count": 3
        },
        "signals": [
          "慢 SQL 增多"
        ]
      }
    ],
    "findings": [
      {
        "hypothesis": "连接池等待与慢 SQL 增多同时出现，优先排查数据库路径",
        "sources": [
          "db",
          "sql"
        ],
        "verify": "对照慢请求的连接等待与 SQL 执行耗时，再查锁等待和事务持续时间。"
      }
    ]
  }
};
