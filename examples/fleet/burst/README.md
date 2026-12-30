# Short latency burst behind an ordinary five-minute percentile

Synthetic regression derived from an incident pattern. All names, times and counts are invented. No original logs, SQL, identifiers or production exports.

A five-minute window contains 60 equal five-second slices with 400 completed requests each. Only six adjacent slices have slow responses. Their slow counts are 5, 10, 20, 30, 40 and 60. A five-minute P95 can stay low while the worst slice has 15% slow traffic. A worker records slow queries, a failed health check and fallback. Several slow requests share traces with deadline errors. Duplicate error lines alone cannot explain the delay.

Expected behavior

1. Find the 30 seconds from 00:07:10 through 00:07:40 UTC (exclusive), peaking at 00:07:35, without supplying the peak time to the detector.
2. Check the entry and its approved dependency. Show timeouts and database-path symptoms as evidence with unknown underlying cause. Never claim a lock or outage. Missing evidence must not turn into a healthy result.
3. Identify two affected paths out of three. The burst has 105 slow requests for `/orders`, 60 for `/items` and none for `/search`. Only approved paths may appear. Trace intersections stay in the local report.
4. With ordinary attempts already used and cooldown elapsed, retain one urgent attempt within six total. Never bypass an exhausted budget. No real message is sent by this regression.
5. Match 37 of 105 slow `/orders` requests to timeouts at `handlers/orders.go:42`. Only one also shows a query timeout. Keep three other error matches separate. `LoadItems` is a logged operation. Without a build mapping the location remains `frame_only`. The notification must omit code details.

[Run the fixture and inspect the collection contract](../../../docs/fleet-burst.md)
