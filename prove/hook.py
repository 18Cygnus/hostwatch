def sub1(s,a,b,n=1):
    assert s.count(a)==n,(s.count(a),a); return s.replace(a,b)
p='internal/alert/engine.go'; s=open(p).read()
s=sub1(s,"	failures                  clock.Tally\n","	failures                  clock.Tally\n	Fault                     func(rule, subject string) bool\n")
s=sub1(s,'!p.includes(host, kind == "check") || !p.judges(i.RuleID) {','!p.includes(host, kind == "check") || !p.judges(i.RuleID) || e.Fault != nil && e.Fault(key.rule, key.subject) {')
s=sub1(s,"!ok && p.includes(m.host, m.check) {","!ok && p.includes(m.host, m.check) && !(e.Fault != nil && e.Fault(key.rule, key.subject)) {")
open(p,'w').write(s)
p='internal/alert/judge.go'; s=open(p).read()
s=sub1(s,"		if err := e.judgePair(p, r, s); err != nil {","		if e.Fault != nil && e.Fault(r.ID, s.id) {\n			continue\n		}\n		if err := e.judgePair(p, r, s); err != nil {")
open(p,'w').write(s)
p='internal/alert/oracle_test.go'; s=open(p).read()
s=sub1(s,'''		if len(f) > 1 {
			o.t.Fatal("traces with failing judgements need a hook the engine does not have", line)
		}
		o.evaluate(true)
''','''		broken := map[string]bool{}
		for _, arg := range f[1:] {
			rule, subject, _ := strings.Cut(strings.TrimPrefix(arg, "fail="), ":")
			broken[oracleID(rule)+oracleID(subject)] = true
		}
		o.engine.Fault = func(rule, subject string) bool { return broken[rule+subject] }
		o.evaluate(true)
		o.engine.Fault = nil
''')
open(p,'w').write(s)
p='internal/alert/engine.go'; s=open(p).read()
s+="""
func (e *Engine) Forget() {
	e.mu.Lock()
	defer e.mu.Unlock()
	clear(e.checked)
}
"""
open(p,'w').write(s)
