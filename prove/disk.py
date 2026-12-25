import re
def sub1(s,a,b):
    assert s.count(a)==1,(s.count(a),a); return s.replace(a,b)
p='internal/alert/forecast.go'; s=open(p).read()
s=sub1(s,"forecastStale  = 3 * time.Minute","forecastStale  = 10 * time.Minute")
s=sub1(s,"forecastCalm   = 5 * time.Minute","forecastCalm   = 30 * time.Second")
open(p,'w').write(s)
p='internal/alert/oracle_test.go'; s=open(p).read()
s=sub1(s,'''{"cpu", "metric_threshold", "today", "group", "main", `{"metric":"cpu","op":"gt","threshold":90,"clear":80,"recover_for_seconds":30}`, 30}''',
 '''{"cpu", "disk_forecast", "today", "group", "main", `{"horizon_seconds":14400,"min_used_pct":70,"clear_horizon_seconds":28800}`, 30}''')
s=sub1(s,'''	o.deliver(host, request, nil)
}

func (o *oracle) deliver''','''	o.deliver(host, request, nil)
	other := Fill{Mount: "/", UsedPct: 20, Left: never, Soon: never}
	var fills []Fill
	switch values["cpu"] {
	case "bad":
		fills = []Fill{other, {Mount: "/data", UsedPct: 90, Left: time.Hour, Soon: time.Hour, Trusted: true, Growing: true}}
	case "mid":
		fills = []Fill{other, {Mount: "/data", UsedPct: 90, Left: 6 * time.Hour, Soon: 6 * time.Hour, Trusted: true, Growing: true}}
	case "safe":
		fills = []Fill{other, {Mount: "/data", UsedPct: 90, Left: 20 * time.Hour, Soon: 20 * time.Hour, Trusted: true, Growing: true}}
	}
	o.engine.mu.Lock()
	o.engine.forecasts[oracleID(host)] = forecasted{o.engine.timers.Elapsed(), fills}
	o.engine.mu.Unlock()
}

func (o *oracle) deliver''')
open(p,'w').write(s)
