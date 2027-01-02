const list = (text) => text.trim().split(/\s+/);
const many = (pairs) => Object.fromEntries(Object.entries(pairs).flatMap(([home, names]) => list(names).map((name) => [name, home])));

export const PACKAGES = {
  P1: 'Comparison tool and inventory', P2: 'Kit A: look and basic controls', P3: 'Data rules', P4: 'Tray, notifications, This device', P5: 'Network, sign-in, password step',
  P6: 'Kit B: overlays', P7: 'Kit C: charts', P8: 'Kit D: calendar, wheels, form parts',
  S1: 'Shell and sign in', S2: 'Overview and First steps', S3: 'Server page and Disk alerts list', S4: 'Incidents', S5: 'Uptime checks and the check editor', S6: 'Alert rules: list and detail', S7: 'Rule editor and suggested rules',
  S8: 'Channels, heartbeat, quiet hours', S9: 'Maintenance and mutes', S10: 'Add host, Edit host, Settings: Hosts', S11: 'Settings: Account, first setup, invite link, the password step',
  S12: 'Settings: Users, invites, all API tokens', S13: 'Settings: Hub', S14: 'Settings: Backups and S3', S15: 'Commands palette, Customize panel, Appearance, Logs page',
};
export const PENDING = list('P2 P3 P4 P5 P6 P7 P8 S1 S2 S3 S4 S5 S6 S7 S8 S9 S10 S11 S12 S13 S14 S15');
export const LEFT = {
  demo: 'only the old prototype draws it, a release never does',
  phone: 'layout under 641 px or an iPhone Home Screen app; SwiftUI covers it',
  browser: 'only a browser can be in this state',
  nobody: 'no screen of the web calls it today',
  agent: 'the agent or an installer calls it, never a person',
};

export const ROUTES = many({ S2: 'overview', S3: 'host', S4: 'incidents', S15: 'logs', S5: 'uptime', S6: 'alerts', S14: 'backups', S11: 'settings' });
export const SETTINGS = many({ S11: 'account', S12: 'users', S10: 'hosts', S13: 'hub', S14: 'backups', S15: 'appearance' });
export const GATES = { setup: 'S11', login: 'S1', invite: 'S11', 404: 'browser', 410: 'S11' };
export const ACTS = many({
  S1: 'nav scope scopemenu side retryconn theme',
  S2: 'sort resort open dismisssteps showsteps',
  S3: 'host close range pickdisk diskfold diskbell diskswitch ssh chartalert',
  S4: 'toinc tohost tab inc move check inccheck incmore incrule',
  S5: 'ucheck uclose utab utype uall urange newcheck uedit urun upause',
  S6: 'arule atoggle afilter atab aurg asupp atest',
  S7: 'newrule aedit adup apreset',
  S8: 'aquiet newchan chedit qedit hbopen hbedit hbtest',
  S9: 'amenu amute aunmute mutes newwin winedit',
  S10: 'addhost hostpause hostedit hostsall groupnew grouprename groupdel tagnew tagdel commandrevoke',
  S11: 'signout sessionrevoke sessionothers tokennew tokenrevoke setpage',
  S12: 'person invite inviterevoke anytokenrevoke',
  S13: 'hubpace hubttl',
  S14: 'bkrun bkverify bkget bkall s3test s3style',
  S15: 'cmdk tune tunehost tunetab setlogocolour setmode setscheme sethint',
  P8: 'copycmd',
  phone: 'mincback mmore',
  demo: 'llevel lrange llive lbrush lqclear lsrcpop lsrc lsrcall areset alogpick incmute',
});
export const DEMO_DRAWN = ['setstate'];
export const STATES = { setup: 'S11', login: 'S1', invite: 'S11', link: 'S11', overview: 'S2', host: 'S3', addhost: 'S10', incidents: 'S4', uptime: 'S5', logs: 'S15', alerts: 'S6', backups: 'S14', settings: 'S11', users: 'S12', hosts: 'S10', hub: 'S13' };
export const STATE = {
  'setup.recoveryiphone': 'phone', 'login.nohttps': 'browser', 'link.notfound': 'browser', 'backups.iphoneready': 'phone', 'backups.iphonehttp': 'phone',
  ...many({ S8: 'alerts.badchannel alerts.topic alerts.reentry alerts.nochannel alerts.quiet alerts.quiethours alerts.heartbeat alerts.beatfail alerts.beatheld alerts.noheartbeat',
    S9: 'alerts.maintenance alerts.mwcalendar alerts.mwtimes alerts.mwweekly alerts.mwrunning alerts.muted' }),
};
export const SHORTCUTS = many({ S1: '[ o j', S15: 'k ,', demo: '/' });
export const BANNERS = 'S1', FLOW = { default: 'S11', host: 'S10', channel: 'S8', alert: 'S4', ack: 'S4', recover: 'S4', backup: 'S14', login: 'S1', done: 'S2' };
export const CONNECTIONS = 'S1';
export const PALETTE = 'S15';
export const FIELDS = { default: 'S13', invite_ttl_hours: 'S12' };

export const FILES = {
  '01-data.js': 'S1', '02-helpers.js': 'P2', '04-state-routing.js': 'S1', '05-theme.js': 'P2', '06-sidebar.js': 'S1', '07-top-bar.js': 'S1', '08-overview.js': 'S2',
  '09-host-detail.js': 'S3', '10-incidents.js': 'S4', '11-uptime-checks.js': 'S5', '12-alert-rules.js': 'S6', '13-logs.js': 'S15', '14-5-state-resilience.js': 'S1',
  '15-digit-roll.js': 'P2', '16-sonner-style-toasts.js': 'P6', '17-events.js': 'S1', '18-custom-themed-select.js': 'P6', '19-modals-4-step.js': 'P6', '20-a-rule-from.js': 'demo',
  '21-add-host.js': 'S10', '22-instant-command-palette.js': 'S15', '23-mobile-more-sheet.js': 'phone', '24-customize-panel.js': 'S15', '25-sidebar-collapse-scope.js': 'S1', '26-hub.js': 'P5',
  '27-public-pages.js': 'S11', '28-alerts-hub.js': 'S6', '29-uptime-hub.js': 'S5', '30-incidents-hub.js': 'S4', '31-backups.js': 'S14', '32-5-date-range.js': 'P8', '32-6-time-wheel.js': 'P8',
  '32-7-clock-popup.js': 'P8', '32-mutes.js': 'S9', '33-maintenance-hub.js': 'S9', '34-quiet-heartbeat.js': 'S8', '35-incident-now.js': 'S4', '36-settings.js': 'S13', '37-people.js': 'S12',
  '38-s3.js': 'S14', '39-hosts.js': 'S10', '40-chart-touch.js': 'P7', '41-disk-alerts.js': 'S3', 'boot.js': 'S1', 'stream-worker.js': 'browser', 'theme-boot.js': 'P2',
  'api/adapters.js': 'P3', 'api/client.js': 'P5', 'api/html.js': 'P2', 'api/store.js': 'P3', 'api/stream.js': 'P5',
};
export const TOASTS = { '10-incidents.js': 1, '12-alert-rules.js': 1, '14-5-state-resilience.js': 1, '16-sonner-style-toasts.js': 1, '17-events.js': 9, '19-modals-4-step.js': 4, '20-a-rule-from.js': 2, '21-add-host.js': 2, '22-instant-command-palette.js': 1, '26-hub.js': 5, '28-alerts-hub.js': 10, '29-uptime-hub.js': 7, '30-incidents-hub.js': 4, '31-backups.js': 6, '32-mutes.js': 1, '33-maintenance-hub.js': 2, '34-quiet-heartbeat.js': 4, '36-settings.js': 2, '37-people.js': 9, '38-s3.js': 2, '39-hosts.js': 3, '41-disk-alerts.js': 2 };
export const DIALOGS = {
  'Add host': 'S10', 'Edit host': 'S10', 'Edit channel': 'S8', 'Add channel': 'S8', 'Edit check': 'S5', 'New check': 'S5', 'Edit maintenance window': 'S9', 'New maintenance window': 'S9',
  'Quiet hours and message timing': 'S8', 'Heartbeat URL': 'S8', 'Save these changes?': 'S13', 'New API token': 'S11', 'Invite someone': 'S12', 'New group': 'S10', 'Rename group': 'S10', 'Delete group': 'S10',
  'New tag': 'S10', 'Delete tag': 'S10', 'Revoke this command?': 'S10', 'Revoke this session?': 'S11', 'Sign out all other sessions?': 'S11', 'Revoke this invite?': 'S12', 'Revoke “…”?': 'S11',
  'a rule (new, edit, copy)': 'S7', 'a person': 'S12',
};
export const POPOVERS = { openDiskPop: 'S3', openSelectMenu: 'P6', openRangeCalendar: 'P8', openClock: 'P8', openCmdk: 'S15', openMobileSheet: 'phone', showTip: 'P6', setFly: 'S1', setTune: 'S15', aMenu: 'S9', openBeat: 'S8', openAlertsTab: 'S6' };
export const OPERATIONS = many({
  P5: 'getSetupStatus getMe getHubStatus getHubSettings getStream listHosts listEvents',
  S1: 'login',
  S2: 'getHostSparklines updateMe',
  S3: 'getHostSeries setDiskAlerts',
  S4: 'listIncidents getIncidentCounts getIncident acknowledgeIncident resolveIncident reopenIncident setRunbookStep',
  S5: 'listChecks getChecksSummary getCheckSparklines getCheck getCheckSeries createCheck updateCheck deleteCheck runCheckNow listAuditEvents',
  S6: 'listAlertRules getAlertRuleHistory',
  S7: 'listRulePresets previewAlertRule createAlertRule updateAlertRule deleteAlertRule',
  S8: 'listChannels createChannel updateChannel deleteChannel testChannel testHeartbeat',
  S9: 'listSilences createSilence endSilence listMaintenanceWindows createMaintenanceWindow updateMaintenanceWindow deleteMaintenanceWindow',
  S10: 'updateHost deleteHost listGroups createGroup renameGroup deleteGroup listTags createTag deleteTag listEnrollmentTokens createEnrollmentToken getEnrollmentToken revokeEnrollmentToken',
  S11: 'getRecoveryKey bootstrapHub previewInvite acceptInvite logout changeMyPassword listMySessions revokeMySession revokeMyOtherSessions listMyTokens createMyToken revokeMyToken',
  S12: 'listUsers updateUser revokeUserSessions listInvites createInvite revokeInvite listAllApiTokens revokeAnyApiToken',
  S13: 'updateHubSettings',
  S14: 'listBackups runBackupNow getBackupSettings updateBackupSettings testBackupTarget downloadBackup verifyBackup',
  nobody: 'getHealth getUser getHostsSummary getHost listCheckResults getAlertRule muteAlertRule unmuteAlertRule muteIncident getChannel getMaintenanceWindow getBackup',
  agent: 'getInstallScript agentEnroll agentPush',
});
