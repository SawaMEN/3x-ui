package mtproto

// After a confirmed native reload drop baselines for deleted users. New or
// reintroduced identities acquire a fresh baseline rather than inheriting an
// old user's counters.
func retainClientBaselines(cur *managed, secrets []SecretEntry) {
	wanted := nativeUserEmails(secrets)
	for name := range cur.last {
		if _, ok := wanted[name]; !ok {
			delete(cur.last, name)
		}
	}
}
