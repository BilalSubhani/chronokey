# Primary cost under steady load, 2026-12-26

`bench/primary-cost.sh 60 300 1500` on the 2-vCPU CX23 dev box, everything on one machine.



Host: 2 vCPU, everything on one machine. CPU is the primary's own time, as a share of one core.

| Commands/s | Setup | Primary CPU | Primary memory | Replica buffer (max) |
|---:|---|---:|---:|---:|
| 991 | alone | 3.3% | 10.1 MB | 0 KB |
| 1006 | replica | 3.6% | 11.9 MB | 52 KB |
| 1003 | chronokey | 3.4% | 12.0 MB | 52 KB |
| 4994 | alone | 5.7% | 12.5 MB | 0 KB |
| 5002 | replica | 6.4% | 12.5 MB | 52 KB |
| 5019 | chronokey | 5.8% | 12.5 MB | 52 KB |

Write to visible in history with Chronokey, under the same load (p50 / p95 / p99):
- 300 shop actions/s: 4.5ms / 11.1ms / 21.2ms
- 1500 shop actions/s: 5.2ms / 11.8ms / 50.3ms
