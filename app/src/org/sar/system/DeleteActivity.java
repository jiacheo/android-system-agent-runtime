package org.sar.system;

import android.app.Activity;
import android.app.Dialog;
import android.os.Bundle;
import android.util.Log;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.widget.TextView;

import java.util.function.Consumer;

/**
 * Separate, explicit confirmation before an environment is destroyed (FR-REV-02). Shown as its own dialog when an
 * app asks for deletion, or from the Agent page. The destructive action is in the error color; leaving cancels.
 */
public class DeleteActivity extends Activity {
    private boolean sent;
    private String id;
    static final java.util.Map<String, DeleteActivity> open = new java.util.concurrent.ConcurrentHashMap<>();

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().setHideOverlayWindows(true);
        setContentView(R.layout.dialog_delete);
        fitWidth(this, getWindow());
        id = getIntent().getStringExtra("agentId");
        // one confirmation per Agent: an app asking again gets a fresh one in place of the earlier one
        if (id == null) { sent = true; finish(); return; }
        DeleteActivity earlier = open.put(id, this);
        if (earlier != null && earlier != this) { earlier.sent = true; earlier.finish(); }
        bind(this, getWindow().getDecorView(), getIntent().getStringExtra("appLabel"), getIntent().getStringExtra("agent"), ok -> {
            sent = true;
            send(id, ok);
            finish();
        });
    }

    @Override
    protected void onDestroy() {
        if (!sent && isFinishing()) send(id, false);
        if (id != null) open.remove(id, this);
        super.onDestroy();
    }

    /** Confirmation from inside another system screen. `done` gets true when the person confirmed. */
    static void confirm(Activity a, String id, String label, String agent, Consumer<Boolean> done) {
        Dialog d = new Dialog(a, R.style.Theme_Sar_Dialog);
        d.requestWindowFeature(Window.FEATURE_NO_TITLE);
        d.setContentView(R.layout.dialog_delete);
        d.getWindow().setHideOverlayWindows(true);
        fitWidth(a, d.getWindow());
        boolean[] answered = {false};
        bind(a, d.getWindow().getDecorView(), label, agent, ok -> {
            answered[0] = true;
            send(id, ok);
            d.dismiss();
            if (done != null) done.accept(ok);
        });
        d.setOnCancelListener(x -> { if (!answered[0]) { answered[0] = true; send(id, false); if (done != null) done.accept(false); } });
        d.show();
    }

    private static void bind(Activity a, View root, String label, String agent, Consumer<Boolean> answer) {
        ((TextView) root.findViewById(R.id.body)).setText(a.getString(R.string.delete_body, agent, label));
        root.findViewById(R.id.cancel).setOnClickListener(v -> answer.accept(false));
        root.findViewById(R.id.confirm).setOnClickListener(v -> answer.accept(true));
    }

    /** M3 dialogs: 280–560dp wide, 24dp+ from the screen edges. */
    static void fitWidth(Activity a, Window w) {
        int screen = a.getResources().getConfiguration().screenWidthDp;
        int width = Math.max(280, Math.min(560, screen - 48));
        w.setLayout(Ui.dp(a, width), ViewGroup.LayoutParams.WRAP_CONTENT);
    }

    private static void send(String id, boolean confirmed) {
        new Thread(() -> {
            try { Sard.op("sys.delete", "agentId", id, "confirmed", confirmed); }
            catch (Exception e) { Log.i(SarApp.TAG, "delete: " + e.getMessage()); }
        }).start();
    }
}
