package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional native integration test. Run under a real display or xvfb-run with
// PI_MANAGER_DESKTOP_TEST=1 and the system WebKitGTK runtime installed.
func TestNativeDesktop(t *testing.T) {
	if os.Getenv("PI_MANAGER_DESKTOP_TEST") != "1" {
		t.Skip("set PI_MANAGER_DESKTOP_TEST=1 to test the native window")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a := desktopTestApp(t)
	cfg := a.config.Get()
	for i := range cfg.Servers {
		cfg.Servers[i].URL = ""
	}
	if err := a.config.SetServers(cfg.Servers); err != nil {
		t.Fatal(err)
	}
	w, err := newDesktop(a)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Destroy()
	var exitAttempts atomic.Int32
	w.(*managedDesktop).exit.terminate = func() { exitAttempts.Add(1) }
	var minimizeAttempts atomic.Int32
	nativeMinimize := w.(*managedDesktop).exit.minimize
	w.(*managedDesktop).exit.minimize = func() {
		minimizeAttempts.Add(1)
		nativeMinimize()
		// Bring the window back so the remaining UI checks can run unattended.
		time.AfterFunc(50*time.Millisecond, func() { w.Dispatch(w.(*managedDesktop).exit.show) })
	}
	if err := w.Bind("smokeMinimizeAttempts", func() int32 { return minimizeAttempts.Load() }); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeRequestExit", w.(*managedDesktop).exit.Request); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeExitAttempts", func() int32 { return exitAttempts.Load() }); err != nil {
		t.Fatal(err)
	}

	if err := setWindowIcon(w.Window()); err != nil {
		t.Fatal("native window icon:", err)
	}
	if err = w.Bind("smokeResize", func(width, height int) { w.Dispatch(func() { w.SetSize(width, height, 0) }) }); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeRestoreZIP", func() string { return base64.StdEncoding.EncodeToString(testBackupZIP(t)) }); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeConfig", a.config.Get); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeBackupDenied", func(string, string, uint64) (BackupResult, error) {
		return BackupResult{}, responseError(APIResponse{Status: 403, Body: `{"error":{"message":"Unable to export configuration","hint":"The current app session is not allowed to export Pi-hole config settings (webserver.api.app_sudo is false)"}}`})
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.Bind("smokeHealth", func() []HostHealth { monitor := &HealthMonitor{app: a}; monitor.Sample(); return monitor.Get() }); err != nil {
		t.Fatal(err)
	}
	w.SetSize(2400, 1000, 0)
	result := make(chan string, 1)
	if err = w.Bind("smokeReport", func(message string) {
		select {
		case result <- message:
		default:
		}
		w.Terminate()
	}); err != nil {
		t.Fatal(err)
	}
	w.Init(`
        window.addEventListener("load", async () => {
            const errors = [];
            window.addEventListener("error", e => errors.push(e.message));
            window.addEventListener("unhandledrejection", e => errors.push(String(e.reason)));
            const inspectNativeRequest=(id,path,method="GET",body="",stream=false)=>{const server=serverById(id);return nativeRequest(id,path,method,body,stream,server.url,server.revision);};
            const assert = (condition, message) => { if (!condition) throw new Error(message); };
            const wait = async test => {
                for (let n=0; n<400; n++) { if (test()) return; await new Promise(r=>setTimeout(r,25)); }
                throw new Error("Timed out waiting for dashboard state: "+String(test));
            };
            try {
                await wait(() => typeof state !== "undefined" && state.ready && document.getElementById("desktopSettings"));
                const rail=document.getElementById("workspaceNav").getBoundingClientRect(),workspace=document.getElementById("tabContent").getBoundingClientRect();
                assert(workspace.width+rail.width >= innerWidth-2 && Math.abs(workspace.right-innerWidth)<2, "Workspace does not fill the available window");
                for(const tab of ["dashboard","queries","searchLists","domains","hosts","clients","lists","gravity","drift"]) {
                    await switchTab(tab);
                    assert(!document.querySelector('[data-loginform],input[type="password"]'),"Login controls outside Settings on first launch: "+tab);
                    assert(document.querySelector("[data-setup-message]")?.textContent===t("setupPiHelp"),"Missing setup guidance for unconfigured servers: "+tab);
                }
                document.querySelector("[data-open-settings]").click();
                await wait(()=>state.activeTab==="settings" && document.activeElement.matches('[data-server="1"] [data-url]'));

                document.querySelector('[data-server="1"] [data-url]').value="http://one.test/api";
                document.querySelector('[data-server="2"] [data-url]').value="http://two.test/api";
                document.querySelector('[data-server="1"] [data-password]').value="saved-one";
                document.querySelector('[data-server="2"] [data-password]').value="saved-two";
                document.getElementById("desktopSettings").requestSubmit();
                await wait(() => state.servers.every(s=>s.connected && !s.checking));
                await setLanguage("en");
                hostHealth=new Map((await smokeHealth()).map(host=>[host.id,host]));renderPills();
                const versionHost=document.querySelector('[data-host-versions="1"]');
                assert(versionHost.querySelector(".upgrade-indicator") && !document.querySelector('[data-host-versions="2"] .upgrade-indicator'),"Update icon does not identify the outdated host");
                assert(!versionHost.textContent.includes("v6.1") && !versionHost.textContent.includes("2026.09.0") && !document.querySelector(".server-versions"),"Versions are still visible outside the hover tooltip");
                assert(versionHost.title.includes("v6.1") && versionHost.title.includes("2026.09.0") && versionHost.title.includes("v6.2") && versionHost.title.includes(t("versionFTL")) && versionHost.title.includes(t("versionWeb")),"Version hover details are missing installed/latest component versions");
                assert(!versionHost.textContent.includes(t("connected")) && !document.querySelector('[data-host-versions="2"]').textContent.includes(t("connected")),"Connected text remains in the status badges");
                assert(versionHost.querySelector(".role-badge").nextElementSibling===versionHost.querySelector(".upgrade-indicator"),"Update indicator is not immediately after Main/Secondary");
                versionHost.focus();versionHost.click();
                assert(document.querySelector("#inspectTitle").textContent.includes("One") && document.querySelectorAll("#inspectDialog tbody tr").length===4,"Version inspector lost its host or component rows");
                assert(document.querySelectorAll("#inspectDialog .version-update").length===2 && document.querySelector("#inspectDialog").textContent.includes("v6.2"),"Version inspector did not show installed/latest component updates");
                const checkVersions=document.querySelector("[data-check-versions]");
                assert(checkVersions && checkVersions.textContent===t("checkVersionsAgain"),"Per-host version recheck is missing");
                checkVersions.click();
                assert(checkVersions.disabled,"Version recheck allowed overlapping requests");
                await wait(()=>!checkVersions.disabled);
                assert(document.querySelector("[data-check-versions]")===checkVersions && document.querySelectorAll("#inspectDialog tbody tr").length===4,"Version recheck replaced the dialog or lost component information");
                const previousVersions=hostHealth.get("1").versions;
                const versionSnapshot=[...hostHealth].map(([id,health])=>({id,...health}));
                const refreshed=versionSnapshot.find(host=>host.id==="1");
                refreshed.versions={...previousVersions,checkedAt:previousVersions.checkedAt+3600,
                    components:previousVersions.components.map(item=>({...item,local:item.latest,status:"current"}))};
                const readHealth=window.nativeMonitor;
                window.nativeMonitor=async()=>versionSnapshot;
                try {
                    document.dispatchEvent(new Event("visibilitychange"));
                    await wait(()=>hostHealth.get("1").versions.checkedAt===refreshed.versions.checkedAt);
                    assert(!versionHost.querySelector(".upgrade-indicator") && !document.querySelector("#inspectDialog .version-update"),"Scheduled version result did not refresh the badge and open dialog");
                    assert(document.querySelector("#inspectDialog .count-note").textContent.includes(fmtDate(refreshed.versions.checkedAt)),"Open dialog still shows the previous check time");
                } finally {window.nativeMonitor=readHealth;}
                hostHealth.get("1").sampledAt++;renderPills();
                assert(document.querySelector('[data-host-versions="1"]')===versionHost,"Health refresh replaced the hovered status badge");
                document.querySelector("[data-inspect-close]").click();
                assert(document.activeElement.dataset.hostVersions==="1","Version inspector did not restore focus after a status refresh");
                assert(document.documentElement.dataset.skTheme===document.documentElement.dataset.theme,"Sekura theme does not match saved theme");
                assert(document.querySelector('#tabs [aria-current="page"]').dataset.tab==="settings","Navigation does not identify the current page");
                assert(document.documentElement.dataset.skDensity==="dense","Dense mode is not the default");
                assert(/^[0-9a-f]{12}$/.test(desktopBuild.uiRevision) && document.querySelector("[data-app-build]").textContent.includes(desktopBuild.version+" · "+desktopBuild.uiRevision),"Settings does not identify the running binary and embedded UI revision");
                assert(!document.querySelector(".navigation-label,.navigation-footer,[data-local-workspace]"),"Removed workspace labels remain in the menu");
                const densityButton=document.getElementById("densityToggle");densityButton.click();
                assert(document.documentElement.dataset.skDensity==="comfortable" && densityButton.getAttribute("aria-pressed")==="false","Comfortable density did not apply");
                await switchTab("settings");
                assert(document.documentElement.dataset.skDensity==="comfortable","Density was lost during navigation");
                document.getElementById("densityToggle").click();
                assert(document.documentElement.dataset.skDensity==="dense","Dense mode did not return");
                const decisionOpener=document.querySelector("[data-backup-config]");decisionOpener.focus();
                const decision=confirmAction("Review this test change",{danger:true});
                assert(document.getElementById("actionDialog").open && document.activeElement.hasAttribute("data-confirm-cancel"),"Confirmation did not focus the safe option");
                assert(await confirmAction("Duplicate decision")===false && document.querySelectorAll("#actionDialog").length===1,"Confirmation dialogs stacked");
                document.getElementById("actionDialog").dispatchEvent(new Event("cancel",{cancelable:true}));
                // Synthetic cancel events do not perform the native default.
                document.querySelector("[data-confirm-cancel]").click();
                assert(await decision===false && document.activeElement===decisionOpener,"Cancel did not restore focus or reject the action");
                const acceptedDecision=confirmAction("Apply this test change");document.querySelector("[data-confirm-accept]").click();
                assert(await acceptedDecision===true && !document.getElementById("actionDialog"),"Confirmation did not resolve the approved action");
                const dismissTest=toast("Notification test","ok");
                assert(document.querySelector("#toastArea [data-sk-toast-dismiss]") && document.getElementById("toastArea").getAttribute("aria-live")==="polite","Notification is not accessible or dismissible");
                dismissTest();
                try {
                    await inspectNativeRequest("1", "invalid-path", "GET", "", false);
                    throw new Error("Invalid request was accepted");
                } catch (error) { assert(error.message.includes("API path"), "Native errors are not Error objects"); }
                assert(!document.getElementById("minimizeTray"),"Minimize-to-tray button was not removed");
                await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                assert(document.querySelector("#exitDialog.sk-dialog > .sk-dialog__panel > .sk-dialog__footer") && !document.querySelector("#exitDialog.exit-dialog"),"Exit confirmation retained its legacy design");
                const exitTheme=localStorage.getItem("ph_combo_theme") || "dark";
                for(const theme of ["light","dark"]) {
                    localStorage.setItem("ph_combo_theme",theme);applyWorkspaceTheme();
                    const surface=getComputedStyle(document.querySelector("#tabContent .card")).backgroundColor;
                    for(const part of [".sk-dialog__panel",".sk-dialog__footer"]) {
                        const actual=getComputedStyle(document.querySelector("#exitDialog "+part)).backgroundColor;
                        assert(actual===surface,"Exit "+part+" does not match the "+theme+" workspace surface: "+actual+" instead of "+surface);
                    }
                }
                localStorage.setItem("ph_combo_theme",exitTheme);applyWorkspaceTheme();
                await smokeRequestExit();
                assert(document.querySelectorAll("#exitDialog").length===1 && document.activeElement.dataset.exitDecision==="cancel","Exit confirmation duplicated or defaulted to Exit");
                document.getElementById("exitDialog").dispatchEvent(new Event("cancel",{cancelable:true}));await wait(()=>!document.getElementById("exitDialog"));
                assert(await smokeExitAttempts()===0 && !desktopConfig.preferences.ph_combo_exit_decision,"Cancel exited or persisted an unchecked choice");
                await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                document.querySelector("[data-exit-remember]").checked=true;
                document.querySelector('[data-exit-decision="cancel"]').click();await wait(()=>!document.getElementById("exitDialog"));
                assert(document.querySelector("[data-exit-behavior]").value==="cancel","Remembered Cancel did not update Settings");
                await smokeRequestExit();await new Promise(r=>setTimeout(r,30));
                assert(!document.getElementById("exitDialog") && await smokeExitAttempts()===0,"Remembered Cancel showed a prompt or exited");
                const exitBehavior=document.querySelector("[data-exit-behavior]");exitBehavior.value="ask";exitBehavior.dispatchEvent(new Event("change"));
                await wait(()=>!exitBehavior.disabled);
                await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                const minimizeButton=document.querySelector('[data-exit-decision="minimize"]');
                assert(minimizeButton.textContent===t("minimize"),"Exit dialog lacks the translated Minimize option");
                minimizeButton.click();await wait(()=>!document.getElementById("exitDialog"));
                assert(await smokeMinimizeAttempts()===1 && await smokeExitAttempts()===0 && desktopConfig.preferences.ph_combo_exit_decision==="ask","Minimize exited or persisted an unchecked decision");
                await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                document.querySelector("[data-exit-remember]").checked=true;
                document.querySelector('[data-exit-decision="minimize"]').click();await wait(()=>!document.getElementById("exitDialog"));
                assert(await smokeMinimizeAttempts()===2 && document.querySelector("[data-exit-behavior]").value==="minimize","Remembered Minimize did not update Settings");
                await smokeRequestExit();await new Promise(r=>setTimeout(r,80));
                assert(await smokeMinimizeAttempts()===3 && await smokeExitAttempts()===0 && !document.getElementById("exitDialog"),"Remembered Minimize showed a prompt or exited");
                exitBehavior.value="ask";exitBehavior.dispatchEvent(new Event("change"));await wait(()=>!exitBehavior.disabled);

                for (const values of Object.values(MESSAGES)) assert(values.length===4 && values.every(Boolean), "Incomplete translation");
                savePreference("dashboard_panel","details");
                await smokeResize(1440,1000);await wait(()=>Math.abs(innerWidth-1440)<5);
                for (const language of ["en","el","sv","da","en"]) {
                    await setLanguage(language);
                    let dashboardRefreshOffset;
                    for (const tab of ["dashboard","queries","searchLists","domains","hosts","clients","lists","gravity","drift","settings"]) {
                        await switchTab(tab);
                        assert(!document.querySelector("#tabContent .btn:not(.sk-button),#tabContent .card:not(.sk-card),#tabContent select:not(.sk-select),#tabContent .table-wrap:not(.sk-table)"),"View contains legacy components: "+tab);
                        const firstCell=document.querySelector("#tabContent .datatable tbody td");
                        if(firstCell)assert(getComputedStyle(firstCell).paddingTop==="4px","Dense row spacing did not apply: "+tab);
                        assert(document.documentElement.lang===language,"Wrong document language");
                        if(["domains","hosts","clients","lists"].includes(tab))assert(document.querySelector("[data-sync-secondaries]")?.textContent===t("syncSecondaries"),"Missing translated resource sync action");
                        if(tab === "domains")assert(document.querySelector(".wildcard-option label").textContent===t("addDomainWildcard") && document.getElementById("domainWildcardHelp").textContent===t("domainWildcardHelp"),"Missing translated wildcard option");
                        else assert(!document.querySelector("[data-domain-wildcard]"),"Wildcard option appeared outside Domains");
                        if(tab === "gravity")assert(document.querySelector("[data-gravity-all]")?.textContent===t("updateGravityAll"),"Missing translated all-server Gravity action");
                        if(tab === "settings")assert(document.querySelector("[data-backup-all]").textContent===t("backupAll") && document.querySelector("[data-backup-config]").textContent===t("backupConfig") && document.querySelector("[data-server-backup]").textContent===t("backupServer"),"Missing translated backup controls");
                        if(tab === "dashboard") {
                            const button=document.querySelector("#summary1 [data-blocking]"),header=document.querySelector("#summary1 .server-card-header").getBoundingClientRect(),box=button.getBoundingClientRect();
                            assert(Math.abs(box.top-header.top)<2 && Math.abs(box.right-header.right)<2,"Blocking button is not at the top right of its card");
                        }
                        if(["dashboard","queries"].includes(tab)) {
                            const controls=document.querySelector(".page-controls"),hosts=controls.querySelector(tab==="dashboard" ? ".dashboard-hosts" : "[data-server-filter]").getBoundingClientRect(),group=controls.querySelector(".refresh-controls"),refresh=group.querySelector("select").getBoundingClientRect(),button=group.querySelector("[data-refresh]").getBoundingClientRect(),status=group.querySelector("[data-refresh-status]").getBoundingClientRect();
                            const offset=refresh.top-controls.getBoundingClientRect().top;
                            if(tab==="dashboard")dashboardRefreshOffset=offset;
                            else assert(Math.abs(offset-dashboardRefreshOffset)<2,"Refresh controls occupy different rows across Dashboard and Queries: "+language);
                            assert(hosts.left<refresh.left && Math.abs(hosts.bottom-refresh.bottom)<2,"Host and refresh fields are not on the same row: "+tab+"/"+language);
                            assert(Math.abs(button.bottom-refresh.bottom)<2 && Math.abs((status.top+status.height/2)-(refresh.top+refresh.height/2))<2,"Refresh button or timestamp is misaligned: "+tab+"/"+language);
                            assert(Math.abs(group.getBoundingClientRect().right-(controls.getBoundingClientRect().right-parseFloat(getComputedStyle(controls).paddingRight)-1))<2,"Refresh group is not aligned right: "+tab);
                            if(tab==="queries") {
                                const fields=[...document.querySelectorAll(".query-filters input,.query-filters select")].map(field=>field.getBoundingClientRect());
                                assert(fields.every(field=>Math.abs(field.bottom-fields[0].bottom)<2),"Query filter fields are misaligned: "+language);
                            }
                        }
                        if(tab==="settings") {
                            assert(document.querySelector('[data-exit-behavior] option[value="minimize"]').textContent===t("exitMinimize"),"Settings lacks the translated Minimize behavior");
                            await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                            assert(document.querySelector('[data-exit-decision="minimize"]').textContent===t("minimize"),"Minimize is not translated: "+language);
                            document.querySelector('[data-exit-decision="cancel"]').click();await wait(()=>!document.getElementById("exitDialog"));
                        }
                        if(tab === "settings")assert(document.querySelector("[data-restore-server]").textContent===t("restoreServer") && document.querySelector("[data-restore-config]").textContent===t("restoreConfig"),"Missing translated restore controls");
                        if(tab === "queries") {
                            assert(document.querySelector('[data-sort="queryResult"]').textContent===t("queryResult"),"Missing translated query outcome column");
                            assert(document.querySelector(".query-result svg")?.getAttribute("aria-hidden")==="true","Query status icon lacks accessible text handling");
                            assert(document.querySelector('[data-query-action="allow"]').textContent===t("allow") && document.querySelector('[data-query-action="deny"]').textContent===t("deny"),"Missing translated query actions");
                        }
                        assert(document.title===t(tab)+" · Pi-Manager" && document.querySelector("header h1").textContent.startsWith("Pi-Manager"),"App branding changed during translation");
                        if(tab!=="dashboard")assert(document.querySelector(".view-heading") && document.querySelector(".view-icon svg"),"Missing workspace styling: "+tab);
                        assert(document.querySelector("#tabs [data-tab=queries]").textContent===t("queries"),"Tab was not translated");
                        const content = document.getElementById("tabContent").innerText;
                        if (language==="en") assert(!/Forespørgsler|Tilføj|Indstillinger|Adgangskode|slået fra/.test(content),"Danish UI remains in English mode");
                        assert(!/Missing UI message/.test(content),"Missing UI message");
                        if (["domains","hosts","lists"].includes(tab)) {
                            const main=document.getElementById("tabContent");
                            main.style.width="850px";
                            for (const group of document.querySelectorAll(".datatable .record-actions")) {
                                const buttons=[...group.querySelectorAll("button")];
                                const first=buttons[0].getBoundingClientRect();
                                assert(buttons.every(b=>Math.abs(b.getBoundingClientRect().top-first.top)<1),"Table actions wrapped: "+tab+"/"+language);
                                const status=group.previousElementSibling?.getBoundingClientRect();
                                if (status) assert(Math.abs((status.top+status.height/2)-(first.top+first.height/2))<3,"Status and actions are misaligned: "+tab);
                            }
                            const bulk=[...document.querySelectorAll(".bulk-toolbar button")].map(b=>b.getBoundingClientRect().top);
                            assert(bulk.every(y=>Math.abs(y-bulk[0])<1),"Bulk buttons wrapped: "+tab+"/"+language);
                            main.style.width="";
                        }
                    }
                }
                await smokeResize(2400,1000);await wait(()=>innerWidth>=2300);
                await switchTab("dashboard");
                const details=document.querySelector("[data-dashboard-panel=details]"),top=document.querySelector("[data-dashboard-panel=top]"),detailsTab=document.getElementById("dashboard-tab-details"),topTab=document.getElementById("dashboard-tab-top");
                assert(!details.hidden && top.hidden && detailsTab.getAttribute("aria-selected")==="true","Details must be the initial dashboard tab");
                assert(document.querySelectorAll(".metric-tile").length===5 && document.querySelector(".metric-ring") && document.querySelector(".metric-sparkline polyline"),"Visual dashboard metrics are missing");
                await wait(()=>!state.page.busy && Chart.getChart(document.querySelector("canvas")));
                const canvas=document.querySelector("canvas"),chart=Chart.getChart(canvas);
                await state.page.refresh();
                assert(document.querySelector("canvas")===canvas && Chart.getChart(canvas)===chart,"Polling recreated charts");
                // Switch during an in-flight poll; the newly selected panel must still load.
                const pendingDetails=state.page.refresh();topTab.click();await pendingDetails;
                await wait(()=>!state.page.busy && document.querySelector("#topDomainscombined .bar-row"));
                assert(details.hidden && !top.hidden && topTab.tabIndex===0 && detailsTab.tabIndex===-1,"Dashboard tabs did not select the top panel");
                topTab.focus();topTab.dispatchEvent(new KeyboardEvent("keydown",{key:"ArrowLeft",bubbles:true}));
                await wait(()=>!state.page.busy && !details.hidden);
                assert(document.activeElement===detailsTab && Chart.getChart(canvas)===chart && chart.width>0,"Keyboard tab selection lost the existing chart");
                topTab.click();await wait(()=>!state.page.busy);
                const blockingButton=document.querySelector('#summary1 [data-blocking]');blockingButton.click();
                assert(blockingButton.disabled,"Blocking toggle was not locked while saving");
                await wait(()=>document.querySelector('#summary1 [data-blocking]').dataset.enable==="true" && !document.querySelector('#summary1 [data-blocking]').disabled);
                document.querySelector('#summary1 [data-blocking]').click();
                await wait(()=>document.querySelector('#summary1 [data-blocking]').dataset.enable==="false" && !document.querySelector('#summary1 [data-blocking]').disabled);
                const refresh=document.querySelector(".refresh-interval");
                assert(refresh.value==="2000","Default dashboard refresh is not two seconds");
                assert(["500","1000","2000","10000","30000","60000"].every(v=>[...refresh.options].some(o=>o.value===v)),"Missing refresh intervals");
                const before=document.getElementById("summary1").textContent;
                refresh.value="500";refresh.dispatchEvent(new Event("change"));
                await wait(()=>document.getElementById("summary1").textContent!==before);
                assert(details.hidden && !top.hidden,"Polling changed the selected dashboard tab");
                await switchTab("queries");await switchTab("dashboard");
                assert(!document.querySelector("[data-dashboard-panel=top]").hidden,"Dashboard tab selection did not survive navigation");
                assert(!document.querySelector("[data-logout],[data-settings-logout]"),"Logout remains outside Settings");
                assert(document.getElementById("serverPills").parentElement.classList.contains("topbar-row"),"Server status is not in the top row");
                const combined=combineDashboard([
                    {summary:{queries:{total:100,blocked:10}},history:{history:[{timestamp:1200,total:10,blocked:1},{timestamp:1800,total:20,blocked:2}]},queryTypes:{types:{A:3}}},
                    {summary:{queries:{total:300,blocked:90}},history:{history:[{timestamp:1800,total:30,blocked:3},{timestamp:1200,total:40,blocked:4}]},queryTypes:{types:{A:7,AAAA:2}}}
                ]);
                assert(combined.summary.queries.total===400 && combined.summary.queries.blocked===100,"Combined totals are incorrect");
                assert(combined.history.history[0].total===50 && combined.history.history[1].total===50,"Histories were merged by position instead of timestamp");
                assert(combined.queryTypes.types.A===10 && combined.queryTypes.types.AAAA===2,"Query types were not aggregated");
                assert(document.querySelector(".metric-blocklistDomains .big-num").textContent===fmtNum(12345),"Blocklist domains must use main, not the sum");
                assert(document.querySelector(".blocklist-warning")?.textContent.includes("Two") && document.querySelector(".blocklist-warning").textContent.includes(fmtNum(12340)),"Secondary blocklist-count warning is missing");
                const countServers=[{id:"1",label:"Main",role:"main",url:"one",connected:true},{id:"2",label:"Secondary",role:"secondary",url:"two",connected:true}];
                const countData=new Map([["1",{summary:{gravity:{domains_being_blocked:100}}}],["2",{summary:{gravity:{domains_being_blocked:80}}}]]);
                const countDrift=blocklistOverview(countData,countServers);
                assert(countDrift.count===100 && countDrift.drift.length===1 && countDrift.drift[0].count===80,"Main blocklist drift was not detected");
                countData.delete("1");assert(blocklistOverview(countData,countServers).count===null,"Unavailable main fell back to secondary's count");
                countData.set("1",{summary:{gravity:{domains_being_blocked:100}}});countServers[1].connected=false;
                assert(blocklistOverview(countData,countServers).unknown.length===1,"Unavailable secondary was treated as matching");
                const host2=document.querySelector('[data-dashboard-host="2"]');host2.checked=false;host2.dispatchEvent(new Event("change",{bubbles:true}));
                await wait(()=>!state.page.busy);
                const totalText=()=>document.querySelector("#summaryCombined .big-num").textContent;
                assert(document.getElementById("summary2").hidden,"Filtered host card is still visible");
                assert(document.querySelector(".blocklist-warning")?.textContent.includes("Two"),"Filtering a secondary hid its blocklist drift warning");
                assert(totalText()===document.querySelector("#summary1 .big-num").textContent,"Host filter did not affect combined totals");
                const host1=document.querySelector('[data-dashboard-host="1"]');host1.checked=false;host2.checked=true;host2.dispatchEvent(new Event("change",{bubbles:true}));
                await wait(()=>!state.page.busy);
                assert(document.querySelector(".metric-blocklistDomains .big-num").textContent===fmtNum(12345),"Filtering main out removed the main-only blocklist count");
                const allHosts=document.querySelector("[data-all-hosts]");allHosts.checked=false;allHosts.dispatchEvent(new Event("change",{bubbles:true}));
                await wait(()=>!state.page.busy);assert(totalText()==="0","Deselected hosts remain in totals");
                allHosts.checked=true;allHosts.dispatchEvent(new Event("change",{bubbles:true}));await wait(()=>!state.page.busy);
                await switchTab("drift");
                document.querySelector("[data-preview-sync]").click();
                await wait(()=>!document.querySelector("[data-preview-sync]").disabled);
                assert(document.querySelector("[data-apply-sync]").disabled,"Sync must wait for explicit row selection");
                const dnsChoice=document.querySelector("[data-drift-select]:not(:disabled)");dnsChoice.click();
                assert(!document.querySelector("[data-apply-sync]").disabled,"Selecting DNS drift did not enable sync");
                document.querySelector("[data-drift-filter]").value="no-match";document.querySelector("[data-drift-filter]").dispatchEvent(new Event("input"));
                assert(document.querySelector("[data-drift-selection]").textContent.includes(t("hiddenSelection",{n:1})),"Hidden selections are not disclosed");
                document.querySelector("[data-drift-filter]").value="";document.querySelector("[data-drift-filter]").dispatchEvent(new Event("input"));
                assert(document.querySelector("[data-drift-select]").checked,"Filtering lost drift selection");
                document.querySelector("[data-clear-drift]").click();assert(document.querySelector("[data-apply-sync]").disabled,"Clear selection did not disable sync");
                document.querySelector("[data-select-drift]").click();
                assert(document.querySelectorAll("tbody tr[data-key]").length===1,"Unexpected drift rows");
                window.confirmAction=()=>true;document.querySelector("[data-apply-sync]").click();
                await wait(()=>document.querySelector("[data-sync-status]").textContent===t("syncDone",{applied:1,failed:0}));
                document.querySelector("[data-preview-sync]").click();await wait(()=>!document.querySelector("[data-preview-sync]").disabled);
                assert(document.querySelector("[data-sync-status]").textContent===t("syncSummary",{changes:0,conflicts:0}),"Sync did not resolve DNS drift");
                assert(document.querySelector("[data-apply-sync]").disabled,"Empty sync should not be applied");
                await switchTab("queries");
                const queryFilter=document.querySelector("[data-filter]"),queryTable=document.querySelector("table");
                queryFilter.value="example.com";queryFilter.dispatchEvent(new Event("input"));
                const queryRate=document.querySelector(".refresh-interval");
                assert(queryRate.value==="2000","Query refresh should be independent");
                await state.page.refresh();
                assert(document.querySelector("[data-filter]")===queryFilter && queryFilter.value==="example.com" && document.querySelector("table")===queryTable,"Query refresh reset controls");
                assert(document.querySelectorAll("tbody tr[data-key]").length===4,"Polling skipped the next query API page");
                for(const status of ["GRAVITY","DENYLIST","REGEX","GRAVITY_CNAME","DENYLIST_CNAME","REGEX_CNAME","EXTERNAL_BLOCKED_IP","EXTERNAL_BLOCKED_NULL","EXTERNAL_BLOCKED_NXRA","EXTERNAL_BLOCKED_EDE15","DBBUSY","SPECIAL_DOMAIN","QUERY_EXTERNAL_BLOCKED_EDE15"])assert(queryOutcome(status)==="blocked","Blocked query status misclassified: "+status);
                for(const status of ["FORWARDED","CACHE","CACHE_STALE","RETRIED","RETRIED_DNSSEC"])assert(queryOutcome(status)==="allowed","Allowed query status misclassified: "+status);
                assert(queryOutcome("UNKNOWN")==="unknown" && queryOutcome("FUTURE_STATUS")==="unknown" && queryOutcome("IN_PROGRESS")==="pending","Unknown or pending query was shown as allowed");
                const queryRow=key=>[...document.querySelectorAll("tbody tr[data-key]")].find(row=>row.dataset.key===key);
                const allowedQuery=queryRow("1:1"),blockedQuery=queryRow("1:2");
                assert(allowedQuery.dataset.queryOutcome==="allowed" && allowedQuery.querySelector(".query-result").textContent===t("allowed"),"Missing allowed query status");
                assert(blockedQuery.dataset.queryOutcome==="blocked" && blockedQuery.querySelector(".query-result").textContent===t("blocked"),"Missing blocked query status");
                assert(queryRow("2:2").dataset.queryOutcome==="blocked","Database-busy block was shown as allowed");
                const originalTheme=document.documentElement.dataset.theme;
                for(const theme of ["light","dark"]) {
                    document.documentElement.dataset.theme=theme;
                    assert(getComputedStyle(allowedQuery.cells[0]).backgroundColor!==getComputedStyle(blockedQuery.cells[0]).backgroundColor,"Allowed and blocked rows have identical colors in "+theme+" mode");
                }
                document.documentElement.dataset.theme=originalTheme;
                const originalQueryRequest=window.nativeRequest;let releaseQueryAction;
                const queryActionGate=new Promise(resolve=>releaseQueryAction=resolve);
                window.nativeRequest=async(...args)=>{if(args[1].startsWith("/domains/") && args[2]==="POST")await queryActionGate;return originalQueryRequest(...args)};
                allowedQuery.querySelector('[data-query-action="allow"]').click();
                await wait(()=>queryRow("1:1").querySelector('[data-query-action="allow"]').disabled);
                await state.page.refresh();
                assert(queryRow("1:1")===allowedQuery && queryRow("1:1").querySelector('[data-query-action="deny"]').disabled,"Polling lost query action interlock or replaced the row");
                assert(queryRow("2:1").querySelector('[data-query-action="deny"]').disabled,"Another host could reverse a pending rule");
                releaseQueryAction();await wait(()=>!queryRow("1:1").querySelector('[data-query-action="allow"]').disabled);
                window.nativeRequest=originalQueryRequest;
                const queryDomains=async id=>JSON.parse((await inspectNativeRequest(id,"/domains","GET","",false)).body).domains;
                let queryRules=await queryDomains("1");
                assert(queryRules.some(item=>item.domain==="example.com" && item.type==="allow" && item.kind==="exact" && item.enabled && item.groups[0]===0),"Query allow did not create an exact allow rule");
                assert((await queryDomains("2")).some(item=>item.domain==="example.com" && item.type==="allow" && item.enabled),"Query allow missed the secondary");
                await api(serverById("1"),"/domains/allow/exact/example.com",{method:"PUT",body:{comment:"existing query rule",groups:[3],enabled:false}});
                queryRow("1:1").querySelector('[data-query-action="allow"]').click();await wait(()=>!queryRow("1:1").querySelector('[data-query-action="allow"]').disabled);
                queryRules=await queryDomains("1");
                assert(queryRules.filter(item=>item.domain==="example.com").length===1 && queryRules.find(item=>item.domain==="example.com").enabled,"Repeated query allow duplicated or failed to enable the existing rule");
                queryRow("1:1").querySelector('[data-query-action="deny"]').click();await wait(()=>!queryRow("1:1").querySelector('[data-query-action="deny"]').disabled);
                queryRules=await queryDomains("1");
                const deniedQueryRule=queryRules.find(item=>item.domain==="example.com");
                assert(deniedQueryRule.type==="deny" && deniedQueryRule.kind==="exact" && deniedQueryRule.comment==="existing query rule" && deniedQueryRule.groups[0]===3 && !queryRules.some(item=>item.domain==="example.com" && item.type==="allow"),"Query deny did not move the exact allow rule or preserve its metadata");
                assert((await queryDomains("2")).some(item=>item.domain==="example.com" && item.type==="deny" && item.groups[0]===0 && item.enabled),"Query block missed the secondary or copied main groups");
                assert(queryRow("1:1").dataset.queryOutcome==="allowed","Saving a rule rewrote a historical query result");
                await api(serverById("1"),"/domains/allow/exact",{method:"POST",body:{domain:["example.com"],type:"allow",kind:"exact",enabled:true,groups:[0]}});
                queryRow("1:1").querySelector('[data-query-action="deny"]').click();await wait(()=>!queryRow("1:1").querySelector('[data-query-action="deny"]').disabled);
                queryRules=await queryDomains("1");assert(queryRules.filter(item=>item.domain==="example.com").length===1 && queryRules.find(item=>item.domain==="example.com").type==="deny","Query deny retained a conflicting exact allow rule");
                window.nativeRequest=async(...args)=>args[0]==="2" && args[1].startsWith("/domains/") && args[2]==="POST" ? {status:200,body:'{"processed":{"errors":[{"error":"query rule rejected"}]}}'} : originalQueryRequest(...args);
                queryRow("2:2").querySelector('[data-query-action="allow"]').click();await wait(()=>!queryRow("2:2").querySelector('[data-query-action="allow"]').disabled);
                assert(document.getElementById("errorArea").textContent.includes("query rule rejected"),"Per-item query rule rejection was hidden");
                assert((await queryDomains("1")).some(item=>item.domain==="older.example.com" && item.type==="allow"),"Secondary rejection prevented a successful write to main");
                await api(serverById("1"),"/domains/allow/exact/older.example.com",{method:"DELETE"});
                assert(!(await queryDomains("2")).some(item=>item.domain==="older.example.com"),"Rejected query action changed the server");
                window.nativeRequest=async(...args)=>{
                    const result=await originalQueryRequest(...args);
                    if(args[1].startsWith("/queries")) {
                        const body=JSON.parse(result.body);
                        for(const item of body.queries)if(item.id===1)item.status=args[0]==="1" ? "IN_PROGRESS" : "FUTURE_STATUS";
                        result.body=JSON.stringify(body);
                    }
                    return result;
                };
                await state.page.refresh();
                assert(queryRow("1:1").dataset.queryOutcome==="pending" && queryRow("1:1").querySelector(".query-result").textContent===t("queryPending"),"Pending row is not distinguished from allowed");
                assert(queryRow("2:1").dataset.queryOutcome==="unknown" && queryRow("2:1").querySelector(".query-result").textContent===t("queryUnknown"),"Unknown row is not neutral");
                window.nativeRequest=originalQueryRequest;await state.page.refresh();
                assert(document.querySelector("[data-filter]")===queryFilter && queryFilter.value==="example.com" && document.querySelector("table")===queryTable,"Query actions reset the filter or table");
                const pause=document.querySelector("[data-pause]"),intervalRect=queryRate.getBoundingClientRect(),pauseRect=pause.getBoundingClientRect(),refreshRect=document.querySelector("[data-refresh]").getBoundingClientRect();
                assert(pauseRect.left>=intervalRect.right && pauseRect.right<=refreshRect.left && Math.abs(pauseRect.bottom-refreshRect.bottom)<2,"Pause is not between interval and Refresh");
                let releasePausedPoll,pausedCalls=0;
                const pausedGate=new Promise(resolve=>releasePausedPoll=resolve);
                window.nativeRequest=async(...args)=>{
                    if(args[1].startsWith("/queries")){pausedCalls++;await pausedGate;const result=await originalQueryRequest(...args);const body=JSON.parse(result.body);body.queries.push({id:777,time:Date.now()/1000,domain:"new.example.com",type:"A",status:"CACHE",client:{ip:"192.168.1.50"}});result.body=JSON.stringify(body);return result;}
                    return originalQueryRequest(...args);
                };
                const frozenText=queryTable.tBodies[0].textContent,inFlightPoll=state.page.refresh();
                await wait(()=>pausedCalls>0);pause.click();releasePausedPoll();await inFlightPoll;
                assert(state.page.paused && pause.textContent===t("resumeQueries") && queryTable.tBodies[0].textContent===frozenText,"Pausing accepted an in-flight poll or changed the frozen snapshot");
                const frozenCalls=pausedCalls;document.dispatchEvent(new Event("visibilitychange"));await new Promise(r=>setTimeout(r,60));
                assert(pausedCalls===frozenCalls,"Visibility change resumed paused queries");
                window.nativeRequest=originalQueryRequest;
                queryRow("1:1").querySelector("[data-query-details]").click();
                const field=key=>document.querySelector('[data-query-field="'+key+'"] dd')?.textContent;
                assert(field("queryDatabaseID")==="1" && field("queryReply").includes("IP") && field("queryReply").includes("19") && field("client").includes("192.168.1.50") && field("queryReceived") && field("queryStatusDetails"),"Query inspector lost API details");
                document.querySelector("[data-query-search]").click();
                await wait(()=>state.activeTab==="searchLists" && !document.querySelector("[data-search-submit]")?.disabled && document.querySelector("tbody tr"));
                assert(document.querySelector("[data-search-domain]").value==="example.com" && document.querySelector("[data-search-host]").value==="1","Search lists did not preserve the clicked domain and origin host");
                assert(document.querySelectorAll("tbody tr").length===2 && document.querySelector("tbody").textContent.includes("https://example.com/a") && document.querySelector("tbody").textContent.includes(t("exactRule")),"Search omitted matching domain rules or subscribed lists");
                document.querySelector("[data-search-host]").value="all";document.querySelector("[data-search-partial]").checked=true;document.querySelector(".search-list-form").requestSubmit();
                await wait(()=>!document.querySelector("[data-search-submit]").disabled);
                assert(document.querySelectorAll("tbody tr").length===4,"Search did not combine results from both hosts");
                await switchTab("queries");
                assert(state.page.paused && document.querySelector("[data-pause]").textContent===t("resumeQueries"),"Paused state did not survive navigation");
                document.querySelector("[data-pause]").click();await wait(()=>!state.page.busy && !state.page.paused);
                assert(document.querySelector(".refresh-interval").value==="2000","Resume lost the selected interval");
                for(const id of ["1","2"])await api(serverById(id),"/domains/deny/exact/example.com",{method:"DELETE"});
                await switchTab("domains");
                const domainForm=document.getElementById("recordForm"),domainTable=document.querySelector("table"),domainFilter=document.querySelector("[data-record-filter]");
                const originalRows=[...document.querySelectorAll("tbody tr[data-key]")];
                assert(originalRows.length===2,"Missing mock domains");
                originalRows[0].querySelector('[data-record-server="1"] [data-action=disable]').click();
                await wait(()=>originalRows[0].querySelector('[data-record-server="1"] .badge')?.textContent===t("disabled"));
                assert(document.getElementById("recordForm")===domainForm && document.querySelectorAll("tbody tr[data-key]")[1]===originalRows[1],"Single mutation replaced unrelated nodes");
                const selectAll=document.querySelector("[data-select-all]");selectAll.checked=true;selectAll.dispatchEvent(new Event("change"));
                document.querySelector('[data-bulk="disable"]').click();
                await wait(()=>[...document.querySelectorAll("tbody .badge")].every(b=>b.textContent===t("disabled")));
                domainFilter.value="example";domainFilter.dispatchEvent(new Event("input"));
                document.querySelector("[data-values]").value="new.example\nsecond-new.example";
                domainForm.requestSubmit();
                await wait(()=>document.querySelectorAll("tbody tr[data-key]").length===4);
                assert(document.getElementById("recordForm")===domainForm && document.querySelector("table")===domainTable && domainFilter.value==="example","Add replaced the page or reset its filter");
                assert(document.querySelector("[data-selected]").textContent===t("selected",{n:2}),"Adding reset the selection");
                const domainData=JSON.parse((await inspectNativeRequest("1","/domains","GET","",false)).body);
                const preserved=domainData.domains.find(d=>d.domain==="ads.example");
                assert(preserved.enabled===false && preserved.comment==="keep comment" && preserved.groups[0]===3,"Toggle lost domain metadata");
                document.querySelector("[data-values]").value="reject.example";
                domainForm.requestSubmit();
                await wait(()=>document.getElementById("errorArea").textContent.includes(t("failedChanges",{n:1})));
                const firstPartial=JSON.parse((await inspectNativeRequest("1","/domains","GET","",false)).body);
                const secondPartial=JSON.parse((await inspectNativeRequest("2","/domains","GET","",false)).body);
                assert(firstPartial.domains.some(d=>d.domain==="reject.example") && !secondPartial.domains.some(d=>d.domain==="reject.example"),"Partial failure was not reflected per server");
                const wildcard=document.querySelector("[data-domain-wildcard]"),domainKind=document.querySelector("[data-record-kind]"),domainType=document.querySelector("[data-record-type]"),addDomain=document.querySelector('#recordForm button[type="submit"]');
                assert(!wildcard.checked && !wildcard.disabled,"Wildcard option must start unchecked");
                wildcard.checked=true;
                document.querySelector("[data-values]").value="wildcard.example\n*.another.example";
                document.querySelector("[data-comment]").value="wildcard test";
                domainForm.requestSubmit();await wait(()=>!addDomain.disabled);
                const wildcardPatterns=["(\\.|^)wildcard\\.example$","(\\.|^)another\\.example$"];
                for(const id of ["1","2"]) {
                    const records=JSON.parse((await inspectNativeRequest(id,"/domains","GET","",false)).body).domains;
                    for(const pattern of wildcardPatterns)assert(records.some(d=>d.domain===pattern && d.kind==="regex" && d.type==="deny" && d.comment==="wildcard test" && d.groups[0]===0 && d.enabled),"Wildcard domain was not saved as a regex with metadata on every target");
                    assert(!records.some(d=>d.kind==="exact" && ["wildcard.example","*.another.example"].includes(d.domain)),"Wildcard addition also created an exact entry");
                }
                const wildcardMatcher=new RegExp(wildcardPatterns[0],"i");
                assert(["wildcard.example","ads.wildcard.example","a.b.wildcard.example"].every(value=>wildcardMatcher.test(value)),"Wildcard regex misses the base domain or nested subdomains");
                assert(["notwildcard.example","wildcardXexample","wildcard.example.other"].every(value=>!wildcardMatcher.test(value)),"Wildcard regex matches outside the requested domain");
                domainType.value="allow";document.querySelector("[data-values]").value="*.allowed.example";
                domainForm.requestSubmit();await wait(()=>!addDomain.disabled);
                for(const id of ["1","2"]) {
                    const records=JSON.parse((await inspectNativeRequest(id,"/domains","GET","",false)).body).domains;
                    assert(records.some(d=>d.domain==="(\\.|^)allowed\\.example$" && d.kind==="regex" && d.type==="allow"),"Wildcard allow entry used the wrong API kind or list");
                }
                wildcard.checked=false;document.querySelector("[data-values]").value="plain.example";
                domainForm.requestSubmit();await wait(()=>!addDomain.disabled);
                wildcard.checked=true;domainKind.value="regex";domainKind.dispatchEvent(new Event("change"));
                assert(!wildcard.checked && wildcard.disabled && document.querySelector(".wildcard-option").hidden,"Manual regex mode still enables wildcard conversion");
                const manualPattern="^manual[0-9]+\\.example$";document.querySelector("[data-values]").value=manualPattern;
                domainForm.requestSubmit();await wait(()=>!addDomain.disabled);
                for(const id of ["1","2"]) {
                    const records=JSON.parse((await inspectNativeRequest(id,"/domains","GET","",false)).body).domains;
                    assert(records.some(d=>d.domain==="plain.example" && d.kind==="exact" && d.type==="allow"),"Unchecked wildcard changed normal exact additions");
                    assert(records.some(d=>d.domain===manualPattern && d.kind==="regex" && d.type==="allow"),"Manual regex was rewritten");
                }
                domainKind.value="exact";domainKind.dispatchEvent(new Event("change"));
                assert(!wildcard.checked && !wildcard.disabled && !document.querySelector(".wildcard-option").hidden,"Returning to exact mode did not restore the wildcard option");
                assert(document.getElementById("recordForm")===domainForm && document.querySelector("table")===domainTable && domainFilter.value==="example","Wildcard addition replaced the form or reset the filter");
                await switchTab("lists");
                const listForm=document.getElementById("recordForm"),listFilter=document.querySelector("[data-record-filter]");
                listFilter.value="example.com";listFilter.dispatchEvent(new Event("input"));
                const listAll=document.querySelector("[data-select-all]");listAll.checked=true;listAll.dispatchEvent(new Event("change"));
                document.querySelector('[data-bulk="disable"]').click();
                await wait(()=>[...document.querySelectorAll("tbody .badge")].every(b=>b.textContent===t("disabled")));
                const listData=JSON.parse((await inspectNativeRequest("1","/lists","GET","",false)).body);
                assert(listData.lists.every(l=>l.enabled===false) && listData.lists[0].groups[0]===3 && listData.lists[0].comment==="keep list","List toggle lost metadata");
                document.querySelector("[data-values]").value="https://example.com/new1\nhttps://example.com/new2";
                listForm.requestSubmit();
                await wait(()=>document.querySelectorAll("tbody tr[data-key]").length===4);
                assert(document.getElementById("recordForm")===listForm && listFilter.value==="example.com","List add reset the page");
                await switchTab("hosts");
                document.querySelector('[data-record-server="1"] [data-action=edit]').click();
                await wait(()=>document.getElementById("dnsEditAddress"));
                const dnsEditor=document.getElementById("dnsEditAddress");
                assert(document.activeElement===dnsEditor && dnsEditor.value==="192.168.1.3","DNS editor did not focus the current address");
                dnsEditor.value="invalid-address";document.querySelector("#actionDialog form").requestSubmit();
                assert(document.getElementById("actionDialog").open && !dnsEditor.validity.valid,"DNS editor accepted an invalid address");
                dnsEditor.value="192.168.1.99";dnsEditor.dispatchEvent(new Event("input"));document.querySelector("#actionDialog form").requestSubmit();
                await wait(()=>document.getElementById("errorArea").textContent.includes(t("restored")));
                const dns=JSON.parse((await inspectNativeRequest("1","/config/dns/hosts","GET","",false)).body);
                assert(dns.config.dns.hosts.includes("192.168.1.3 nas.home"),"DNS rollback did not restore the original value");
                const quickCases=[
                    {kind:"domains",source:{domain:"quick.example",type:"deny",kind:"exact",comment:"from main",groups:[3],enabled:false},extra:{domain:"secondary-only.example",type:"deny",kind:"exact",groups:[0]}},
                    {kind:"hosts",source:{ip:"192.168.1.70",name:"quick.home",raw:"192.168.1.70 quick.home"},extra:{ip:"192.168.1.71",name:"secondary-only.home",raw:"192.168.1.71 secondary-only.home"}},
                    {kind:"clients",source:{client:"192.168.1.80",comment:"from main",groups:[3]},extra:{client:"192.168.1.81",comment:"secondary only",groups:[0]}},
                    {kind:"lists",source:{address:"https://example.com/quick",type:"block",comment:"from main",groups:[3],enabled:false},extra:{address:"https://example.com/secondary-only",type:"block",groups:[0]}}
                ];
                for(const {kind,source,extra} of quickCases) {
                    await sendRecordRequest(serverById("2"),recordCreateRequest(kind,extra));
                    if(kind === "hosts") {
                        const before=recordItems(kind,await api(serverById("2"),RECORD_PATHS[kind])).find(item=>item.name==="nas.home");
                        await api(serverById("2"),recordDeletePath(kind,before),{method:"DELETE"});
                        await api(serverById("2"),"/config/dns/hosts/"+encodeURIComponent("192.168.1.72 nas.home"),{method:"PUT"});
                    }
                    if(kind === "clients")await api(serverById("2"),"/clients/192.168.1.50",{method:"PUT",body:{comment:"secondary drift",groups:[0]}});
                    await switchTab(kind);
                    // Simulate a main-server edit made outside this open view.
                    await sendRecordRequest(serverById("1"),recordCreateRequest(kind,source));
                    const syncButton=document.querySelector("[data-sync-secondaries]"),form=document.getElementById("recordForm"),table=document.querySelector("table"),filter=document.querySelector("[data-record-filter]");
                    const filterValue=kind === "clients" ? "192.168.1.80" : "quick";
                    filter.value=filterValue;filter.dispatchEvent(new Event("input"));
                    const target=document.querySelector('[data-target="2"]');target.checked=false;target.dispatchEvent(new Event("change"));
                    assert(syncButton.disabled,"Resource sync accepted no selected secondaries");
                    target.checked=true;target.dispatchEvent(new Event("change"));
                    assert(!syncButton.disabled,"Resource sync ignored selected secondary");
                    window.confirmAction=()=>false;syncButton.click();
                    await wait(()=>!syncButton.disabled && document.querySelector("[data-record-sync-status]").textContent===t("syncCancelled"));
                    let secondary=recordItems(kind,await api(serverById("2"),RECORD_PATHS[kind]));
                    assert(!secondary.some(item=>recordKey(kind,item)===recordKey(kind,source)),"Cancelling resource sync mutated the secondary");
                    const originalPreview=window.nativePreviewSync;let previewArgs,confirmation;
                    window.nativePreviewSync=(...args)=>{previewArgs=args;return originalPreview(...args)};
                    window.confirmAction=message=>{confirmation=message;return true};
                    syncButton.click();await wait(()=>!syncButton.disabled && document.querySelector("[data-record-sync-status]").textContent.startsWith("Applied:"));
                    window.nativePreviewSync=originalPreview;
                    assert(JSON.stringify(previewArgs)==='[["2"],["'+kind+'"],false]',"Resource sync scope included another resource, main target, or mirror deletions");
                    assert(confirmation.includes("One") && confirmation.includes("Two") && confirmation.includes(t(kind)),"Resource sync confirmation omits direction or resource");
                    secondary=recordItems(kind,await api(serverById("2"),RECORD_PATHS[kind]));
                    const copied=secondary.find(item=>recordKey(kind,item)===recordKey(kind,source));
                    assert(copied && (kind === "hosts" ? copied.ip===source.ip : copied.comment===source.comment && copied.groups[0]===3),"Resource sync did not copy main values and group assignments: "+kind);
                    assert(secondary.some(item=>recordKey(kind,item)===recordKey(kind,extra)),"Resource sync deleted a secondary-only entry");
                    if(kind === "clients")assert(secondary.find(item=>item.client==="192.168.1.50").comment==="Desktop","Resource sync did not update a changed client");
                    assert(document.getElementById("recordForm")===form && document.querySelector("table")===table && filter.value===filterValue,"Resource sync replaced the page or reset the filter");
                    const copiedRow=[...document.querySelectorAll("tbody tr[data-key]")].find(row=>row.dataset.key===recordKey(kind,source));
                    assert(copiedRow && !copiedRow.querySelector('[data-record-server="1"]').textContent.includes(t("missing")),"Resource sync left stale main-server values in the table: "+kind);
                    if(kind === "domains")assert(document.querySelector("[data-record-sync-errors]").textContent.includes("simulated partial failure"),"Resource sync concealed a partial failure");
                    if(kind === "hosts")assert(secondary.find(item=>item.name==="nas.home").ip==="192.168.1.3","Resource sync did not replace changed DNS values");
                }
                const originalCopy=window.nativeCopyRecord,copyCalls=[];
                window.nativeCopyRecord=(...args)=>{copyCalls.push(args.slice(0,3));return originalCopy(...args)};
                for(const kind of ["domains","clients","lists"]) {
                    for(const mode of ["row","bulk"]) {
                        const item={domain:"copy-"+mode+".example",type:kind==="lists" ? "block" : "deny",kind:"exact",client:mode==="row" ? "192.168.1.91" : "192.168.1.92",address:"https://example.com/copy-"+mode,comment:"source two",groups:[3],enabled:false};
                        await sendRecordRequest(serverById("2"),recordCreateRequest(kind,item));
                        await switchTab(kind);
                        const filter=document.querySelector("[data-record-filter]");filter.value="";filter.dispatchEvent(new Event("input"));
                        const row=[...document.querySelectorAll("tbody tr[data-key]")].find(row=>row.dataset.key===recordKey(kind,item));
                        assert(row,"Copy source row missing");
                        if(mode==="row")row.querySelector('[data-record-server="1"] [data-action="copy"]').click();
                        else {
                            for(const target of document.querySelectorAll("[data-target]")){target.checked=target.dataset.target==="1";target.dispatchEvent(new Event("change"));}
                            row.querySelector("[data-select]").click();document.querySelector('[data-bulk="copy"]').click();
                        }
                        await wait(()=>!document.querySelector("[data-refresh-records]").disabled);
                        const copied=recordItems(kind,await api(serverById("1"),RECORD_PATHS[kind])).find(value=>recordKey(kind,value)===recordKey(kind,item));
                        assert(copied && copied.comment==="source two" && copied.groups[0]===3,"Copy lost source identity or metadata: "+kind+"/"+mode);
                    }
                }
                assert(copyCalls.length===6 && copyCalls.every(args=>args[0]==="2" && args[1]==="1"),"Row/bulk copy bypassed native group mapping or selected the wrong source");
                window.nativeCopyRecord=originalCopy;
                await switchTab("gravity");
                document.getElementById("gravBtn1").click();
                await wait(()=>document.getElementById("gravLog1").textContent.includes("Gravity complete ✓"));
                await wait(()=>!gravityState.get("1").running);
                const originalRequest=window.nativeRequest,gravityCalls=[];
                let releaseGravity;
                const gravityGate=new Promise(resolve=>releaseGravity=resolve);
                window.nativeRequest=async(...args)=>{if(args[1].startsWith("/action/gravity")){gravityCalls.push(args[0]);await gravityGate;}return originalRequest(...args)};
                document.getElementById("gravBtn1").click();
                document.querySelector("[data-gravity-all]").click();
                assert(gravityCalls.join(",")==="1,2" && document.querySelector("[data-gravity-all]").disabled,"All-server Gravity missed a server or restarted a running update");
                await switchTab("dashboard");releaseGravity();
                await wait(()=>!gravityState.get("1").running && !gravityState.get("2").running);
                await switchTab("gravity");
                assert(["1","2"].every(id=>document.getElementById("gravLog"+id).textContent.includes("Gravity complete ✓")),"All-server Gravity lost per-host logs after switching views");
                window.nativeRequest=async(...args)=>{if(args[1].startsWith("/action/gravity")){gravityCalls.push(args[0]);if(args[0]==="1")return {status:500};}return originalRequest(...args)};
                state.servers[1].connected=false;await state.page.refresh();
                document.querySelector("[data-gravity-all]").click();
                await wait(()=>!gravityState.get("1").running);
                assert(gravityCalls.join(",")==="1,2,1" && document.getElementById("gravLog1").textContent.includes("500"),"All-server Gravity ran a logged-out host or concealed an error: "+JSON.stringify({calls:gravityCalls,log:document.getElementById("gravLog1").textContent,connected:state.servers.map(s=>s.connected)}));
                state.servers[1].connected=true;await state.page.refresh();
                document.querySelector("[data-gravity-all]").click();
                await wait(()=>!gravityState.get("1").running && !gravityState.get("2").running);
                assert(gravityCalls.join(",")==="1,2,1,1,2" && document.getElementById("gravLog2").textContent.includes("Gravity complete ✓"),"A failed Gravity update prevented another host from completing");
                window.nativeRequest=originalRequest;
                await switchTab("settings");
                document.querySelector('[data-server="1"] [data-name]').value="Updated desktop name";
                document.getElementById("desktopSettings").requestSubmit();
                await wait(()=>desktopConfig.servers[0].label==="Updated desktop name");
                assert(document.querySelectorAll("[data-settings-logout]").length===2,"Settings must contain logout controls");
                document.querySelector('[data-settings-logout="1"]').click();
                await wait(()=>!state.servers[0].connected);
                assert(!document.querySelector('[data-settings-logout="1"]') && document.querySelector('[data-loginform="1"]'),"Settings logout did not update locally");
                for(const tab of ["dashboard","queries","searchLists","domains","hosts","clients","lists","gravity","drift"]) {
                    await switchTab(tab);
                    assert(!document.querySelector('[data-loginform],input[type="password"]'),"Login controls outside Settings after disconnect: "+tab);
                    assert(document.querySelector("[data-setup-message]")?.textContent===t("setupPiHelp") && document.querySelector("[data-setup-servers]").textContent.includes(serverById("1").label),"Disconnected server did not direct the user to Settings: "+tab);
                }
                for(const language of ["el","sv","da","en"]) {
                    await setLanguage(language);
                    assert(document.querySelector("[data-open-settings]").textContent===t("goToSettings") && document.querySelector("[data-setup-message]").textContent===t("setupPiHelp"),"Setup message was not translated");
                }
                document.querySelector("[data-open-settings]").click();
                await wait(()=>state.activeTab==="settings" && document.activeElement.matches('[data-server="1"] [data-password]'));
                const savedLogin=document.querySelector('[data-loginform="1"] input');savedLogin.value="updated-one";
                state.page.drawHealth();assert(document.querySelector('[data-loginform="1"] input')===savedLogin && savedLogin.value==="updated-one","Health refresh reset a typed password");
                document.querySelector('[data-loginform="1"]').requestSubmit();
                await wait(()=>state.servers[0].connected && document.querySelector('[data-settings-logout="1"]'));
                assert(document.querySelector('[data-server="1"] [data-password]').value==="updated-one","Manual login left the settings password stale");
                document.getElementById("desktopSettings").requestSubmit();
                await wait(()=>!document.querySelector('#desktopSettings button[type="submit"]').disabled);
                assert((await smokeConfig()).servers[0].password==="updated-one","Saving Settings erased the successful login password");
                document.querySelector('[data-server="1"] [data-password]').value="saved-one";
                await login(serverById("1"),"newer-one");
                assert(document.querySelector('[data-server="1"] [data-password]').value==="saved-one","Login overwrote an intentional unsaved password edit");
                document.getElementById("desktopSettings").requestSubmit();
                await wait(()=>!document.querySelector('#desktopSettings button[type="submit"]').disabled);
                assert((await smokeConfig()).servers[0].password==="saved-one","Saving an intentional password edit failed");
                await switchTab("dashboard");
                assert(!document.querySelector("[data-setup-notice]"),"Successful Settings login left a stale setup notice");
                await switchTab("settings");
                const backupForm=document.getElementById("desktopSettings"),backupName=document.querySelector('[data-server="1"] [data-name]');
                const backupBeforeDenied=window.nativeBackupServer;
                window.nativeBackupServer=window.smokeBackupDenied;
                document.querySelector('[data-server-backup="1"]').click();
                await wait(()=>backupState.servers.get("1")?.error && !backupState.servers.get("1").running);
                for(const language of ["en","da","el","sv"]) {
                    await setLanguage(language);
                    const displayed=document.querySelector('[data-health-server="1"] [data-server-backup-status]').textContent;
                    assert(displayed.includes("FTLCONF_webserver_api_app_sudo=true") && displayed.includes("sudo pihole-FTL --config webserver.api.app_sudo true"),"Permission error omitted Docker or native instructions");
                    assert(humanError(new Error("HTTP 403: Unable to export configuration"))===t("appSudoDenied"),"Older permission response without hint was not translated");
                    assert(document.querySelector("[data-backup-permissions]").textContent===t("backupPermissions"),"Settings permission guidance was not translated");
                }
                await setLanguage("en");
                assert(serverById("1").connected,"Backup permissions error logged out a valid session");
                assert(humanError(new Error("restore cancelled: could not back up current server: HTTP 403: Unable to export configuration: webserver.api.app_sudo is false")).includes("app_sudo"),"Restore permission denial was mislabeled as a timeout");
                window.nativeBackupServer=backupBeforeDenied;
                document.querySelector('[data-server-backup="1"]').click();
                await wait(()=>backupState.servers.get("1")?.path && !backupState.servers.get("1").running);
                assert(backupState.servers.get("1").path.endsWith(".zip") && document.querySelector('[data-health-server="1"] [data-server-backup-status]').textContent.includes(backupState.servers.get("1").path),"Server backup did not show its saved ZIP path");
                document.querySelector("[data-backup-config]").click();
                await wait(()=>backupState.config?.path && !backupState.config.running);
                assert(backupState.config.path.endsWith(".json") && document.querySelector("[data-config-backup-status]").textContent.includes(backupState.config.path),"App settings backup did not show its saved JSON path");
                const realBackup=window.nativeBackupServer,backupCalls=[];let releaseBackup;
                const backupGate=new Promise(resolve=>releaseBackup=resolve);
                window.nativeBackupServer=async(id,...identity)=>{backupCalls.push(id);await backupGate;if(id==="2")throw new Error("simulated backup failure");return realBackup(id,...identity)};
                document.querySelector('[data-server-backup="1"]').click();
                document.querySelector("[data-backup-all]").click();
                assert(backupCalls.join(",")==="1,2" && document.querySelector("[data-backup-all]").disabled,"Batch backup restarted a running backup or missed a host");
                await switchTab("dashboard");releaseBackup();
                await wait(()=>!backupState.servers.get("1").running && !backupState.servers.get("2").running);
                await switchTab("settings");
                assert(backupState.servers.get("1").path && document.querySelector('[data-health-server="2"] [data-server-backup-status]').textContent.includes("simulated backup failure"),"Batch backup lost successful results or concealed a per-host error across navigation");
                window.nativeBackupServer=realBackup;
                document.querySelector('[data-server-backup="2"]').click();
                await wait(()=>backupState.servers.get("2")?.path && !backupState.servers.get("2").running);
                assert(!document.querySelector('[data-health-server="2"] [data-server-backup-status]').classList.contains("backup-error"),"Retrying a failed backup did not clear the error");
                const afterBackupForm=document.getElementById("desktopSettings"),afterBackupName=document.querySelector('[data-server="1"] [data-name]');
                state.page.drawHealth();
                assert(document.getElementById("desktopSettings")===afterBackupForm && document.querySelector('[data-server="1"] [data-name]')===afterBackupName,"Backup progress replaced the Settings form");
                assert(backupForm!==afterBackupForm && backupName!==afterBackupName,"Navigation test did not recreate the Settings view");
                assert(document.querySelector("[data-restore-server]").textContent===t("restoreServer") && document.querySelector("[data-restore-config]").textContent===t("restoreConfig"),"Restore actions missing");
                const restoreInput=document.querySelector("[data-restore-zip]"),restoreFiles=new DataTransfer();
                restoreFiles.items.add(new File([Uint8Array.from(atob(await smokeRestoreZIP()),c=>c.charCodeAt(0))],"server-backup.zip",{type:"application/zip"}));
                restoreInput.files=restoreFiles.files;
                document.querySelector("[data-restore-target]").value="2";
                for(const input of document.querySelectorAll("[data-restore-section]"))input.checked=input.dataset.restoreSection==="groups";
                const realConfirm=window.confirmAction;let restoreConfirmation="";
                window.confirmAction=message=>{restoreConfirmation=message;return false};
                document.querySelector("[data-restore-server-form]").requestSubmit();
                assert(!restoreState.running && !restoreState.result && restoreConfirmation.includes("two.test") && restoreConfirmation.includes("server-backup.zip"),"Restore did not confirm target and file or ignored cancellation");
                window.confirmAction=()=>true;
                document.querySelector("[data-restore-server-form]").requestSubmit();
                await Promise.resolve();
                assert(restoreState.running && document.querySelector("[data-restore-config]").disabled && restoreInput.disabled,"Restore allowed concurrent jobs");
                await switchTab("dashboard");
                await wait(()=>!restoreState.running);
                await switchTab("settings");
                assert(!restoreState.error && restoreState.result.includes("two.test") && document.querySelector("[data-restore-status]").textContent.includes(".zip") && !serverById("2").connected,"Server restore lost result or retained its session");
                await login(serverById("2"),"saved-two");state.page.drawHealth();
                const restoreAppFiles=new DataTransfer();
                restoreAppFiles.items.add(new File([JSON.stringify({servers:desktopConfig.servers,preferences:{ph_combo_language:"sv",ph_combo_theme:"light"}})],"settings.json",{type:"application/json"}));
                document.querySelector("[data-restore-json]").files=restoreAppFiles.files;
                document.querySelector("[data-restore-config-form]").requestSubmit();
                await Promise.resolve();
                await wait(()=>!restoreState.running);
                assert(!restoreState.error && currentLanguage==="sv" && document.documentElement.dataset.theme==="light" && document.querySelector("[data-restore-status]").textContent.includes(".json") && state.servers.every(s=>!s.connected),"App settings restore did not apply preferences, reset sessions and show previous-config backup");
                await Promise.all(state.servers.map(s=>login(s,s.password)));await setLanguage("en");
                window.confirmAction=realConfirm;
                for(let n=2;n<10;n++)document.getElementById("desktopAdd").click();
                assert(document.querySelectorAll("#desktopServers [data-server]").length===10 && document.getElementById("desktopAdd").disabled,"Settings must allow ten servers");
                const role=document.querySelector('[data-server="10"] [data-role]');role.value="main";role.dispatchEvent(new Event("change",{bubbles:true}));
                assert(document.querySelector('[data-server="1"] [data-role]').value==="secondary","Choosing a main left two main servers");
                document.getElementById("desktopSettings").requestSubmit();await wait(()=>state.servers.length===10 && state.servers[9].role==="main");
                try {await fetch("/api10/auth");throw new Error("Unconfigured host 10 accepted")}catch(error){assert(error.message.includes("Settings"),"Transport did not route server ID 10")}
                for(const width of [320,400,650,1000]) {
                    await smokeResize(width,1000);await wait(()=>Math.abs(innerWidth-width)<5);
                    assert(document.getElementById("workspaceNav").hidden && document.getElementById("workspaceNav").inert,"Closed navigation exposes hidden controls");
                    document.getElementById("navigationToggle").focus();document.getElementById("navigationToggle").click();
                    assert(document.getElementById("workspaceNav").getAttribute("aria-modal")==="true" && document.getElementById("tabContent").closest("[inert]"),"Narrow navigation is not modal");
                    document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
                    assert(document.getElementById("workspaceNav").hidden && !document.getElementById("tabContent").closest("[inert]") && document.activeElement.id==="navigationToggle","Navigation Escape did not close and restore focus");
                    for(const tab of ["settings","dashboard","queries","searchLists","domains","hosts","clients","lists","gravity","drift"]) {
                        await switchTab(tab);
                        const main=document.getElementById("tabContent"),header=document.querySelector("header");
                        assert(main.scrollWidth<=innerWidth+1,"Page overflow at "+width+"/"+tab+": "+main.scrollWidth+" "+JSON.stringify([...main.querySelectorAll("*")].filter(element=>element.clientWidth>0 && element.scrollWidth>element.clientWidth+1).slice(0,12).map(element=>({tag:element.tagName,class:element.className,text:element.textContent.slice(0,60),right:element.getBoundingClientRect().right,scrollWidth:element.scrollWidth,width:element.clientWidth,overflow:getComputedStyle(element).overflowX}))));
                        assert(header.scrollWidth<=innerWidth+1,"Header overflow at "+width+"/"+tab);
                    }
                }
                await smokeResize(2400,1000);await wait(()=>innerWidth>=2300);await switchTab("settings");
                document.querySelector('[data-remove="10"]').click();
                assert(document.querySelector('[data-server="1"] [data-role]').value==="main","Removing main did not elect a replacement");
                for(let n=3;n<10;n++)document.querySelector('[data-remove="'+n+'"]').click();
                document.getElementById("desktopSettings").requestSubmit();await wait(()=>state.servers.length===2);
                await switchTab("dashboard");
                assert(!document.querySelector("[data-logout],[data-settings-logout]"),"Logout exists outside Settings");
                await nativePreference("ph_combo_theme","light");
                if (errors.length) throw new Error(errors.join("; "));
                await nativePreference("ph_combo_exit_decision","ask");
                await smokeRequestExit();await wait(()=>document.getElementById("exitDialog")?.open);
                assert(document.querySelector('[data-exit-decision="exit"]').textContent===t("exit") && document.querySelector(".exit-remember").textContent.trim()===t("rememberDecision"),"Exit dialog labels missing");
                document.querySelector("[data-exit-remember]").checked=true;
                document.querySelector('[data-exit-decision="exit"]').click();await wait(()=>!document.getElementById("exitDialog"));
                assert(await smokeExitAttempts()===1,"Exit was not dispatched after confirmation");
                await smokeReport("ok");
            } catch (error) { await smokeReport(String(error)+"\n"+String(error.stack || "")); }
        });`)
	w.SetHtml(desktopHTML(a.config.Get()))
	timer := time.AfterFunc(60*time.Second, func() {
		select {
		case result <- "native window timed out":
		default:
		}
		w.Terminate()
	})
	defer timer.Stop()
	w.Run()
	if message := <-result; message != "ok" {
		t.Fatal(message)
	}
	if a.config.Get().Servers[0].Label != "Updated desktop name" || a.config.Get().Servers[0].Password != "saved-one" || a.config.Get().Preferences["ph_combo_theme"] != "light" || a.config.Get().Preferences[exitPreference] != "exit" {
		t.Fatal("desktop settings were not persisted")
	}
	backups, err := os.ReadDir(filepath.Join(filepath.Dir(a.config.path), "backups"))
	if err != nil || len(backups) < 4 {
		t.Fatal("native backup controls did not save the expected files", err)
	}
	for _, file := range backups {
		if strings.HasSuffix(file.Name(), ".part") {
			t.Fatal("native backup left an incomplete file")
		}
		if strings.HasSuffix(file.Name(), ".zip") {
			if err := validateBackupZIP(filepath.Join(filepath.Dir(a.config.path), "backups", file.Name())); err != nil {
				t.Fatal("native backup ZIP is invalid", err)
			}
		}
	}
}
