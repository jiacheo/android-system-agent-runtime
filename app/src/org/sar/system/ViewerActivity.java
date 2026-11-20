package org.sar.system;

import android.app.Activity;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.Base64;
import android.view.MotionEvent;
import android.view.View;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.TextView;

import org.json.JSONObject;

/**
 * Optional viewer for one Agent's graphical session (FR-GUI-09). Closing it changes nothing. "Take control"
 * gives the person exclusive input (the Agent's input is refused until "Hand back", FR-GUI-10). What the person
 * types here goes straight to the session and is never logged (FR-GUI-14).
 */
public class ViewerActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private String id;
    private ImageView image;
    private View banner, take, controls, loading;
    private EditText input;
    private boolean takeover, running, unavailable;
    private int frameW = 1, frameH = 1;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE); // the person's typing is not screen-captured
        setContentView(R.layout.activity_viewer);
        Ui.edgeToEdge(this, findViewById(R.id.root));
        id = getIntent().getStringExtra("agentId");
        ((TextView) findViewById(R.id.subtitle)).setText(getIntent().getStringExtra("title"));
        findViewById(R.id.nav).setOnClickListener(v -> finish());
        banner = findViewById(R.id.banner);
        image = findViewById(R.id.frame);
        take = findViewById(R.id.take);
        controls = findViewById(R.id.controls);
        loading = findViewById(R.id.loading);
        input = findViewById(R.id.input);
        image.setOnTouchListener((v, ev) -> {
            if (!takeover || ev.getAction() != MotionEvent.ACTION_UP) return true;
            float[] p = toFrame(ev.getX(), ev.getY());
            if (p != null) input("action", "click", "x", (int) p[0], "y", (int) p[1]);
            return true;
        });
        take.setOnClickListener(v -> setControl(true));
        findViewById(R.id.hand_back).setOnClickListener(v -> setControl(false));
        findViewById(R.id.send).setOnClickListener(v -> sendText());
        findViewById(R.id.enter).setOnClickListener(v -> input("action", "key", "keys", "Return"));
        input.setOnEditorActionListener((v, action, ev) -> { if (action == EditorInfo.IME_ACTION_SEND) { sendText(); return true; } return false; });
        render();
    }

    private final Runnable pollAgain = this::poll;

    @Override protected void onResume() { super.onResume(); running = true; main.removeCallbacks(pollAgain); poll(); }
    @Override protected void onPause() { running = false; main.removeCallbacks(pollAgain); super.onPause(); }

    private void sendText() {
        String t = input.getText().toString();
        input.setText("");
        if (!t.isEmpty()) input("action", "type", "text", t);
    }

    private float[] toFrame(float x, float y) {
        float vw = image.getWidth(), vh = image.getHeight();
        float scale = Math.min(vw / frameW, vh / frameH);
        float ox = (vw - frameW * scale) / 2, oy = (vh - frameH * scale) / 2;
        float fx = (x - ox) / scale, fy = (y - oy) / scale;
        if (fx < 0 || fy < 0 || fx >= frameW || fy >= frameH) return null;
        return new float[]{fx, fy};
    }

    private void poll() {
        if (!running) return;
        new Thread(() -> {
            try {
                JSONObject r = Sard.op("sys.gui.capture", "agentId", id);
                byte[] png = Base64.decode(r.optString("pngB64"), Base64.DEFAULT);
                Bitmap bm = BitmapFactory.decodeByteArray(png, 0, png.length);
                JSONObject g = r.optJSONObject("gui");
                main.post(() -> {
                    unavailable = false;
                    if (bm != null) { frameW = bm.getWidth(); frameH = bm.getHeight(); image.setImageBitmap(bm); loading.setVisibility(View.GONE); }
                    if (g != null) takeover = g.optBoolean("userControlled");
                    render();
                });
            } catch (Exception e) {
                main.post(() -> {
                    unavailable = true;
                    Ui.tintBanner(banner, R.drawable.ic_warning, getString(R.string.viewer_unavailable, e.getMessage()),
                            R.color.m3_error_container, R.color.m3_on_error_container);
                });
            }
            main.post(() -> { main.removeCallbacks(pollAgain); if (running) main.postDelayed(pollAgain, 900); });
        }).start();
    }

    private void render() {
        if (!unavailable) {
            if (takeover) Ui.tintBanner(banner, R.drawable.ic_touch, getString(R.string.viewer_control), R.color.m3_tertiary_container, R.color.m3_on_tertiary_container);
            else Ui.tintBanner(banner, R.drawable.ic_visibility, getString(R.string.viewer_watching), R.color.m3_secondary_container, R.color.m3_on_secondary_container);
        }
        take.setVisibility(takeover ? View.GONE : View.VISIBLE);
        controls.setVisibility(takeover ? View.VISIBLE : View.GONE);
    }

    private void setControl(boolean want) {
        new Thread(() -> {
            try { Sard.op(want ? "sys.takeover" : "sys.handback", "agentId", id); main.post(() -> { takeover = want; render(); }); }
            catch (Exception e) { main.post(() -> Ui.tintBanner(banner, R.drawable.ic_warning, e.getMessage(), R.color.m3_error_container, R.color.m3_on_error_container)); }
        }).start();
    }

    private void input(Object... kv) {
        Object[] all = new Object[kv.length + 2];
        all[0] = "agentId";
        all[1] = id;
        System.arraycopy(kv, 0, all, 2, kv.length);
        new Thread(() -> {
            try { Sard.op("sys.gui.input", all); }
            catch (Exception e) { main.post(() -> Ui.tintBanner(banner, R.drawable.ic_warning, e.getMessage(), R.color.m3_error_container, R.color.m3_on_error_container)); }
        }).start();
    }
}
