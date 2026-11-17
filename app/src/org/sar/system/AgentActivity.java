package org.sar.system;

import android.app.Activity;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import android.view.LayoutInflater;
import android.view.View;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

/**
 * One Agent's page, laid out like App info: header with state, action tiles (View screen, Pause/Resume,
 * Revoke/Allow), why it is stopped or limited, activity, storage with Delete workspace, and details.
 */
public class AgentActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Runnable refresher = this::refresh;
    private LinearLayout list;
    private String id;
    private boolean busy;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        id = getIntent().getStringExtra("agentId");
        setContentView(R.layout.activity_scaffold);
        Ui.edgeToEdge(this, findViewById(R.id.root));
        Ui.collapsingTitle(this, "", true);
        findViewById(R.id.large_title).setVisibility(View.GONE);
        list = findViewById(R.id.list);
    }

    @Override protected void onResume() { super.onResume(); SarApp.listeners.add(refresher); refresh(); }
    @Override protected void onPause() { SarApp.listeners.remove(refresher); super.onPause(); }

    private void refresh() {
        new Thread(() -> {
            JSONObject found = null;
            try {
                JSONArray as = Sard.op("sys.list", "user", android.os.Process.myUserHandle().hashCode()).optJSONArray("agents");
                for (int i = 0; as != null && i < as.length(); i++)
                    if (id.equals(as.optJSONObject(i).optString("agentId"))) found = as.optJSONObject(i);
            } catch (Exception e) { Log.w(SarApp.TAG, "agent page: " + e.getMessage()); }
            JSONObject a = found;
            main.post(() -> { if (a == null) finish(); else show(a); });
        }).start();
    }

    private void show(JSONObject a) {
        if (isDestroyed()) return;
        int scroll = findViewById(R.id.scroll).getScrollY();
        list.removeAllViews();
        String state = a.optString("state"), label = a.optString("appLabel"), agent = a.optString("agent"), pkg = a.optString("pkg");
        boolean allowed = "allowed".equals(a.optString("consent")), retained = a.optBoolean("retained");
        ((TextView) findViewById(R.id.bar_title)).setText(label);

        View h = LayoutInflater.from(this).inflate(R.layout.agent_header, list, false);
        ((ImageView) h.findViewById(R.id.icon)).setImageDrawable(Ui.appIcon(this, pkg));
        ((TextView) h.findViewById(R.id.app_label)).setText(label);
        ((TextView) h.findViewById(R.id.agent_name)).setText(getString(R.string.agent_name, agent));
        ((TextView) h.findViewById(R.id.state)).setText(Ui.stateLabel(this, state, retained));
        h.findViewById(R.id.dot).setBackgroundTintList(ColorStateList.valueOf(getColor(Ui.stateColor(state))));
        LinearLayout actions = h.findViewById(R.id.actions);
        JSONObject gui = a.optJSONObject("gui");
        if (gui != null && !"stopped".equals(gui.optString("state")) && allowed)
            action(actions, R.drawable.ic_visibility, R.string.action_view, () -> startActivity(
                    new Intent(this, ViewerActivity.class).putExtra("agentId", id).putExtra("title", label + " · " + agent)));
        if (allowed && !"paused".equals(state)) action(actions, R.drawable.ic_pause, R.string.action_pause, () -> act("sys.pause"));
        if ("paused".equals(state)) action(actions, R.drawable.ic_play, R.string.action_resume, () -> act("sys.resume"));
        if (allowed) action(actions, R.drawable.ic_block, R.string.action_revoke, () -> act("sys.revoke"));
        if (!allowed && !retained && !"uninstalled".equals(state)) action(actions, R.drawable.ic_check_circle, R.string.action_allow, () -> act("sys.allow"));
        if (actions.getChildCount() == 0) actions.setVisibility(View.GONE);
        list.addView(h);

        JSONObject in = a.optJSONObject("interrupted"), lim = a.optJSONObject("limited");
        if (in != null) Ui.banner(list, R.drawable.ic_warning, getString(R.string.notice_stopped, in.optString("reason")), R.color.m3_error_container, R.color.m3_on_error_container);
        if (a.has("pauseReason")) Ui.banner(list, R.drawable.ic_pause, getString(R.string.notice_paused, a.optString("pauseReason")), R.color.m3_secondary_container, R.color.m3_on_secondary_container);
        if (lim != null) Ui.banner(list, R.drawable.ic_info, getString(R.string.notice_limited, lim.optString("reason")), R.color.m3_tertiary_container, R.color.m3_on_tertiary_container);

        Ui.section(list, R.string.section_activity);
        JSONArray tasks = a.optJSONArray("tasks");
        int running = 0;
        StringBuilder names = new StringBuilder();
        for (int i = 0; tasks != null && i < tasks.length(); i++) {
            JSONObject t = tasks.optJSONObject(i);
            if (!"running".equals(t.optString("state"))) continue;
            running++;
            String n = t.optString("name", t.optString("key", ""));
            if (!n.isEmpty()) names.append(names.length() > 0 ? ", " : "").append(n);
        }
        Ui.row(list, R.drawable.ic_terminal, getString(R.string.row_tasks), running + (names.length() > 0 ? " · " + names : ""), null);
        Ui.row(list, R.drawable.ic_web, getString(R.string.row_screen), screenText(gui), null);

        Ui.section(list, R.string.section_storage);
        JSONObject st = a.optJSONObject("storage");
        View storage;
        if (st != null && st.has("usedBytes")) {
            long used = st.optLong("usedBytes"), total = Math.max(1, st.optLong("totalBytes"));
            storage = Ui.row(list, R.drawable.ic_folder, getString(R.string.row_workspace),
                    getString(R.string.storage_used, Ui.bytes(this, used), Ui.bytes(this, total)), null);
            ProgressBar p = storage.findViewById(R.id.progress);
            p.setVisibility(View.VISIBLE);
            p.setProgress((int) Math.min(1000, used * 1000 / total));
        } else {
            Ui.row(list, R.drawable.ic_folder, getString(R.string.row_workspace), getString(R.string.storage_none), null);
        }
        if (a.optBoolean("envCreated") || !allowed) {
            Button del = new Button(this, null, 0, R.style.Button_Outlined);
            del.setText(R.string.action_delete);
            del.setTextColor(getColor(R.color.m3_error));
            del.setCompoundDrawablesRelativeWithIntrinsicBounds(R.drawable.ic_delete, 0, 0, 0);
            del.setCompoundDrawableTintList(ColorStateList.valueOf(getColor(R.color.m3_error)));
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
            lp.setMarginStart(Ui.dp(this, 72));
            del.setOnClickListener(v -> DeleteActivity.confirm(this, id, label, agent, ok -> { if (ok) finish(); else refresh(); }));
            list.addView(del, lp);
        }

        Ui.section(list, R.string.section_details);
        Ui.row(list, R.drawable.ic_public, getString(R.string.row_network),
                getString(a.optBoolean("network") ? R.string.row_network_on : R.string.row_network_off), null);
        Ui.row(list, R.drawable.ic_info, getString(R.string.row_package), pkg, null);
        findViewById(R.id.scroll).post(() -> findViewById(R.id.scroll).scrollTo(0, scroll));
    }

    private String screenText(JSONObject gui) {
        if (gui == null) return getString(R.string.screen_stopped);
        if (gui.optBoolean("userControlled")) return getString(R.string.screen_user);
        switch (gui.optString("state")) {
            case "running": return getString(R.string.screen_running);
            case "starting": return getString(R.string.screen_starting);
            case "crashed": return getString(R.string.screen_crashed);
            default: return getString(R.string.screen_stopped);
        }
    }

    private void action(LinearLayout row, int icon, int label, Runnable r) {
        View v = LayoutInflater.from(this).inflate(R.layout.item_action, row, false);
        ((ImageView) v.findViewById(R.id.icon)).setImageResource(icon);
        ((TextView) v.findViewById(R.id.label)).setText(label);
        v.setOnClickListener(x -> { if (!busy) r.run(); });
        row.addView(v);
    }

    private void act(String op) {
        busy = true;
        new Thread(() -> {
            String msg;
            try { JSONObject r = Sard.op(op, "agentId", id); msg = r.has("stoppedInMs") ? getString(R.string.stopped_in, (int) r.optLong("stoppedInMs")) : null; }
            catch (Exception e) { msg = e.getMessage(); }
            String m = msg;
            main.post(() -> { busy = false; if (m != null) Toast.makeText(this, m, Toast.LENGTH_SHORT).show(); refresh(); });
        }).start();
    }
}
