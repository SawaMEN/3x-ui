package zapret2

import (
	"strings"
	"testing"
)

func TestMTProtoFirewallGenerationIsLocalAndExclusive(t *testing.T){
	workers:=[]mtprotoWorker{{port:8443,queue:2500,profile:MTProtoProfileV2},{port:9443,queue:2501,profile:MTProtoProfileV3}}
	batch:=mtprotoFirewallBatch(true,workers)
	for _,s:=range []string{"delete table inet xui_telemt_zapret2","ports { 8443, 9443 }","hook input","hook output","tcp dport 8443","tcp sport 9443","queue num 2501 bypass","ct reply packets 1-40"}{
		if !strings.Contains(batch,s){t.Fatalf("missing %s: %s",s,batch)}
	}
	if strings.Contains(batch,"hook forward")||strings.Contains(batch,"xui_zapret2 ")||strings.Contains(batch,"flush ruleset"){t.Fatal("unrelated traffic affected")}
	if _,err:=normalizeMTProtoPlans([]MTProtoProfile{{Ports:[]int{443}},{Ports:[]int{443}}});err==nil{t.Fatal("duplicate port accepted")}
}
