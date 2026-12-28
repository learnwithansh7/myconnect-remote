package com.myconnect.remote;

import android.content.Intent;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Bundle;
import android.text.InputType;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import androidx.appcompat.app.AppCompatActivity;

import com.myconnect.remote.core.ApiClient;
import com.myconnect.remote.core.AppPrefs;
import com.myconnect.remote.core.DebugLog;
import com.myconnect.remote.core.HostHealth;
import com.myconnect.remote.ui.DiagnosticsDialog;

import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;

public class MainActivity extends AppCompatActivity {

    // Kept for MyConnectService / MyConnectTileService compatibility (wired fully in Phase 7)
    public static final String EXTRA_ACTION = "mc_action";
    public static final String ACTION_AUTOCONNECT = "autoconnect";
    public static final String ACTION_PRIVACY = "privacy";
    public static final String ACTION_DISCONNECT = "disconnect";

    private static MainActivity sActive;

    private TextView networkChip;
    private View statusDot;
    private TextView statusTitle;
    private TextView statusSubtitle;
    private TextView latencyBadge;
    private TextView errorBox;
    private TextView lastCheckedText;

    private TextView valVersion;
    private TextView valCapture;
    private TextView valEncoder;
    private TextView valAudio;
    private TextView valFfmpeg;
    private TextView valViewers;
    private TextView valUptime;
    private TextView valTurn;

    private EditText urlInput;
    private Button checkBtn;
    private Button logBtn;
    private TextView deviceFooter;

    private boolean checking = false;
    private final DebugLog.Listener logListener = this::updateLogButtonText;

    public static void dispatchRemoteAction(String action) {
        DebugLog.info("ACTION", "Remote action received: " + action);
        if (sActive != null && !sActive.isFinishing()) {
            sActive.runOnUiThread(() -> sActive.handleAction(action));
        }
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        sActive = this;

        buildDashboardUi();
        DebugLog.addListener(logListener);
        updateLogButtonText();
        refreshNetworkChip();

        String action = getIntent() != null ? getIntent().getStringExtra(EXTRA_ACTION) : null;
        if (action != null && !action.isEmpty()) {
            handleAction(action);
        } else {
            runHealthCheck(AppPrefs.getBaseUrl(this));
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        String action = intent != null ? intent.getStringExtra(EXTRA_ACTION) : null;
        if (action != null && !action.isEmpty()) {
            handleAction(action);
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        refreshNetworkChip();
        updateLogButtonText();
    }

    @Override
    protected void onDestroy() {
        DebugLog.removeListener(logListener);
        if (sActive == this) sActive = null;
        super.onDestroy();
    }

    private void handleAction(String action) {
        if (ACTION_AUTOCONNECT.equals(action)) {
            runHealthCheck(AppPrefs.getBaseUrl(this));
        } else {
            Toast.makeText(this, "Available after Phase 3/6 streaming", Toast.LENGTH_SHORT).show();
        }
    }

    private void buildDashboardUi() {
        ScrollView scroll = new ScrollView(this);
        scroll.setBackgroundColor(Color.parseColor("#060A12"));
        scroll.setFillViewport(true);

        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        int p = dp(16);
        content.setPadding(p, dp(18), p, dp(24));
        scroll.addView(content);

        // --- Header ---
        LinearLayout header = new LinearLayout(this);
        header.setOrientation(LinearLayout.HORIZONTAL);
        header.setGravity(Gravity.CENTER_VERTICAL);

        LinearLayout brandCol = new LinearLayout(this);
        brandCol.setOrientation(LinearLayout.VERTICAL);

        TextView appTitle = new TextView(this);
        appTitle.setText("MyConnect");
        appTitle.setTextColor(Color.WHITE);
        appTitle.setTextSize(24);
        appTitle.setTypeface(Typeface.DEFAULT_BOLD);
        brandCol.addView(appTitle);

        TextView phaseTag = new TextView(this);
        phaseTag.setText("Phase 1 Foundation  •  v2.1.0-p1");
        phaseTag.setTextColor(Color.parseColor("#60A5FA"));
        phaseTag.setTextSize(12);
        brandCol.addView(phaseTag);

        header.addView(brandCol, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        networkChip = new TextView(this);
        networkChip.setText("Checking...");
        networkChip.setTextColor(Color.parseColor("#E2E8F0"));
        networkChip.setTextSize(11);
        networkChip.setTypeface(Typeface.DEFAULT_BOLD);
        networkChip.setPadding(dp(10), dp(6), dp(10), dp(6));
        networkChip.setBackground(roundRect("#1E293B", 20, "#334155"));
        header.addView(networkChip);

        content.addView(header, marginBottom(16));

        // --- Live Host Status Card ---
        LinearLayout statusCard = card();
        LinearLayout statusRow = new LinearLayout(this);
        statusRow.setOrientation(LinearLayout.HORIZONTAL);
        statusRow.setGravity(Gravity.CENTER_VERTICAL);

        statusDot = new View(this);
        statusDot.setBackground(circle("#F59E0B"));
        LinearLayout.LayoutParams dotLp = new LinearLayout.LayoutParams(dp(12), dp(12));
        dotLp.rightMargin = dp(10);
        statusRow.addView(statusDot, dotLp);

        statusTitle = new TextView(this);
        statusTitle.setText("CHECKING HOST...");
        statusTitle.setTextColor(Color.WHITE);
        statusTitle.setTextSize(16);
        statusTitle.setTypeface(Typeface.DEFAULT_BOLD);
        statusRow.addView(statusTitle, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        latencyBadge = new TextView(this);
        latencyBadge.setText("-- ms");
        latencyBadge.setTextColor(Color.parseColor("#94A3B8"));
        latencyBadge.setTextSize(12);
        latencyBadge.setTypeface(Typeface.MONOSPACE);
        latencyBadge.setPadding(dp(8), dp(4), dp(8), dp(4));
        latencyBadge.setBackground(roundRect("#060A12", 8, "#1E293B"));
        statusRow.addView(latencyBadge);

        statusCard.addView(statusRow);

        statusSubtitle = new TextView(this);
        statusSubtitle.setText(AppPrefs.getBaseUrl(this) + "/api/health");
        statusSubtitle.setTextColor(Color.parseColor("#94A3B8"));
        statusSubtitle.setTextSize(12);
        statusSubtitle.setPadding(0, dp(8), 0, 0);
        statusCard.addView(statusSubtitle);

        errorBox = new TextView(this);
        errorBox.setVisibility(View.GONE);
        errorBox.setTextColor(Color.parseColor("#FCA5A5"));
        errorBox.setTextSize(12);
        errorBox.setPadding(dp(12), dp(10), dp(12), dp(10));
        errorBox.setBackground(roundRect("#2A1215", 8, "#7F1D1D"));
        LinearLayout.LayoutParams errLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        errLp.topMargin = dp(10);
        statusCard.addView(errorBox, errLp);

        lastCheckedText = new TextView(this);
        lastCheckedText.setText("Last checked: --");
        lastCheckedText.setTextColor(Color.parseColor("#64748B"));
        lastCheckedText.setTextSize(11);
        lastCheckedText.setPadding(0, dp(8), 0, 0);
        statusCard.addView(lastCheckedText);

        content.addView(statusCard, marginBottom(14));

        // --- Host Details Grid ---
        LinearLayout specsCard = card();
        specsCard.addView(sectionLabel("HOST DETAILS"));

        valVersion = addSpecPairRow(specsCard, "Host Version", "Capture Engine");
        valCapture = (TextView) specsCard.getTag(R_RIGHT);
        valEncoder = addSpecPairRow(specsCard, "Video Encoder", "Audio Output");
        valAudio = (TextView) specsCard.getTag(R_RIGHT);
        valFfmpeg = addSpecPairRow(specsCard, "FFmpeg", "Active Viewers");
        valViewers = (TextView) specsCard.getTag(R_RIGHT);
        valUptime = addSpecPairRow(specsCard, "Host Uptime", "TURN Relay");
        valTurn = (TextView) specsCard.getTag(R_RIGHT);

        content.addView(specsCard, marginBottom(14));

        // --- Server URL Card ---
        LinearLayout urlCard = card();
        urlCard.addView(sectionLabel("SERVER URL"));

        urlInput = new EditText(this);
        urlInput.setText(AppPrefs.getBaseUrl(this));
        urlInput.setHint("https://your-host.ts.net");
        urlInput.setHintTextColor(Color.parseColor("#475569"));
        urlInput.setTextColor(Color.WHITE);
        urlInput.setTextSize(13);
        urlInput.setSingleLine(true);
        urlInput.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        urlInput.setImeOptions(EditorInfo.IME_ACTION_DONE);
        urlInput.setPadding(dp(12), dp(10), dp(12), dp(10));
        urlInput.setBackground(roundRect("#060A12", 8, "#334155"));
        urlInput.setOnEditorActionListener((v, actionId, event) -> {
            if (actionId == EditorInfo.IME_ACTION_DONE) {
                saveAndCheck();
                return true;
            }
            return false;
        });
        urlCard.addView(urlInput, marginBottom(10));

        LinearLayout presetRow = new LinearLayout(this);
        presetRow.setOrientation(LinearLayout.HORIZONTAL);

        Button funnelBtn = smallBtn("Use Tailscale Default", "#1E293B", Color.parseColor("#CBD5E1"));
        funnelBtn.setOnClickListener(v -> {
            urlInput.setText(AppPrefs.DEFAULT_BASE_URL);
            saveAndCheck();
        });
        presetRow.addView(funnelBtn, weightLp(1f, dp(6)));

        Button saveBtn = smallBtn("Save & Check", "#2563EB", Color.WHITE);
        saveBtn.setOnClickListener(v -> saveAndCheck());
        presetRow.addView(saveBtn, weightLp(1f, 0));

        urlCard.addView(presetRow);
        content.addView(urlCard, marginBottom(14));

        // --- Primary Actions ---
        checkBtn = primaryBtn("Check Host Health Now", "#2563EB", Color.WHITE);
        checkBtn.setOnClickListener(v -> runHealthCheck(AppPrefs.getBaseUrl(this)));
        content.addView(checkBtn, marginBottom(10));

        logBtn = primaryBtn("Diagnostics & Debug Log", "#1E293B", Color.parseColor("#E2E8F0"));
        logBtn.setOnClickListener(v -> DiagnosticsDialog.show(this, () -> runHealthCheck(AppPrefs.getBaseUrl(this))));
        content.addView(logBtn, marginBottom(10));

        Button nextBtn = primaryBtn("Continue to Login  (Phase 2 — Next)", "#0F172A", Color.parseColor("#64748B"));
        nextBtn.setBackground(roundRect("#0F172A", 12, "#1E293B"));
        nextBtn.setOnClickListener(v -> Toast.makeText(
                this,
                "Phase 1 complete! Next step: Phase 2 adds native Login, 2FA & saved sessions.",
                Toast.LENGTH_LONG).show());
        content.addView(nextBtn, marginBottom(16));

        // --- Device Info Footer ---
        deviceFooter = new TextView(this);
        deviceFooter.setTextColor(Color.parseColor("#64748B"));
        deviceFooter.setTextSize(11);
        deviceFooter.setGravity(Gravity.CENTER);
        deviceFooter.setText(Build.MANUFACTURER + " " + Build.MODEL
                + "  •  Android " + Build.VERSION.RELEASE + " (SDK " + Build.VERSION.SDK_INT + ")"
                + "\nABI: " + TextUtils.join(", ", Build.SUPPORTED_ABIS));
        content.addView(deviceFooter);

        setContentView(scroll);
    }

    // Internal tag ID for pairing two spec values per row without extra classes
    private static final int R_RIGHT = 0x7f0b1234;

    private TextView addSpecPairRow(LinearLayout parent, String leftLabel, String rightLabel) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rLp.topMargin = dp(8);

        LinearLayout leftBox = specCell(leftLabel);
        TextView leftVal = (TextView) leftBox.getChildAt(1);
        row.addView(leftBox, weightLp(1f, dp(8)));

        LinearLayout rightBox = specCell(rightLabel);
        TextView rightVal = (TextView) rightBox.getChildAt(1);
        row.addView(rightBox, weightLp(1f, 0));

        parent.addView(row, rLp);
        parent.setTag(R_RIGHT, rightVal);
        return leftVal;
    }

    private LinearLayout specCell(String label) {
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setBackground(roundRect("#060A12", 8, "#1E293B"));
        box.setPadding(dp(10), dp(8), dp(10), dp(8));

        TextView k = new TextView(this);
        k.setText(label);
        k.setTextColor(Color.parseColor("#64748B"));
        k.setTextSize(10);
        box.addView(k);

        TextView v = new TextView(this);
        v.setText("—");
        v.setTextColor(Color.parseColor("#E2E8F0"));
        v.setTextSize(13);
        v.setTypeface(Typeface.DEFAULT_BOLD);
        v.setPadding(0, dp(2), 0, 0);
        box.addView(v);

        return box;
    }

    private void saveAndCheck() {
        String clean = AppPrefs.saveBaseUrl(this, urlInput.getText().toString());
        urlInput.setText(clean);
        DebugLog.info("UI", "Saved server URL: " + clean);
        runHealthCheck(clean);
    }

    private void runHealthCheck(String baseUrl) {
        if (checking) return;
        checking = true;
        refreshNetworkChip();

        checkBtn.setEnabled(false);
        checkBtn.setText("Checking Host...");
        statusDot.setBackground(circle("#F59E0B"));
        statusTitle.setText("CHECKING HOST...");
        statusTitle.setTextColor(Color.parseColor("#FDE68A"));
        statusSubtitle.setText(baseUrl + "/api/health");
        errorBox.setVisibility(View.GONE);
        latencyBadge.setText("...");

        ApiClient.checkHealth(this, baseUrl, health -> {
            checking = false;
            checkBtn.setEnabled(true);
            checkBtn.setText("Check Host Health Now");
            renderHealth(health);
            updateLogButtonText();
        });
    }

    private void renderHealth(HostHealth h) {
        String now = new SimpleDateFormat("HH:mm:ss", Locale.US).format(new Date());
        lastCheckedText.setText("Last checked: " + now + "  •  Network: " + ApiClient.getNetworkLabel(this));
        statusSubtitle.setText(h.checkedUrl);
        latencyBadge.setText(h.latencyMs >= 0 ? h.latencyMs + " ms" : "-- ms");

        if (h.ok) {
            statusDot.setBackground(circle("#22C55E"));
            statusTitle.setText("HOST ONLINE");
            statusTitle.setTextColor(Color.parseColor("#86EFAC"));
            latencyBadge.setTextColor(Color.parseColor("#86EFAC"));
            errorBox.setVisibility(View.GONE);

            valVersion.setText(h.version);
            valCapture.setText(h.capture);
            valEncoder.setText(h.encoder);
            valAudio.setText(h.audioAvailable ? "Ready" : "Unavailable");
            valAudio.setTextColor(Color.parseColor(h.audioAvailable ? "#86EFAC" : "#FCA5A5"));
            valFfmpeg.setText(h.ffmpegFound ? "Found" : "Missing");
            valFfmpeg.setTextColor(Color.parseColor(h.ffmpegFound ? "#86EFAC" : "#FCA5A5"));
            valViewers.setText(String.valueOf(h.activeViewers));
            valUptime.setText(h.formatUptime());
            valTurn.setText(h.turnConfigured ? "Configured" : "Direct");
        } else {
            statusDot.setBackground(circle("#EF4444"));
            statusTitle.setText("HOST OFFLINE");
            statusTitle.setTextColor(Color.parseColor("#FCA5A5"));
            latencyBadge.setTextColor(Color.parseColor("#FCA5A5"));
            errorBox.setVisibility(View.VISIBLE);
            errorBox.setText(h.errorMessage);

            valVersion.setText("—");
            valCapture.setText("—");
            valEncoder.setText("—");
            valAudio.setText("—");
            valAudio.setTextColor(Color.parseColor("#E2E8F0"));
            valFfmpeg.setText("—");
            valFfmpeg.setTextColor(Color.parseColor("#E2E8F0"));
            valViewers.setText("—");
            valUptime.setText("—");
            valTurn.setText("—");
        }
    }

    private void refreshNetworkChip() {
        String net = ApiClient.getNetworkLabel(this);
        networkChip.setText(net);
        boolean offline = "No Network".equals(net);
        networkChip.setBackground(roundRect(offline ? "#450A0A" : "#0C2D48", 20, offline ? "#991B1B" : "#1D4ED8"));
        networkChip.setTextColor(Color.parseColor(offline ? "#FCA5A5" : "#BFDBFE"));
    }

    private void updateLogButtonText() {
        if (logBtn == null) return;
        int total = DebugLog.getCount();
        int warnErr = DebugLog.getWarnErrorCount();
        if (warnErr > 0) {
            logBtn.setText("Diagnostics & Debug Log  (" + total + " • " + warnErr + " err/warn)");
        } else {
            logBtn.setText("Diagnostics & Debug Log  (" + total + ")");
        }
    }

    private LinearLayout card() {
        LinearLayout ll = new LinearLayout(this);
        ll.setOrientation(LinearLayout.VERTICAL);
        ll.setBackground(roundRect("#0B1120", 14, "#1E293B"));
        int p = dp(14);
        ll.setPadding(p, p, p, p);
        return ll;
    }

    private TextView sectionLabel(String text) {
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextColor(Color.parseColor("#64748B"));
        tv.setTextSize(11);
        tv.setTypeface(Typeface.DEFAULT_BOLD);
        tv.setPadding(0, 0, 0, dp(6));
        return tv;
    }

    private Button primaryBtn(String label, String bgHex, int textColor) {
        Button b = new Button(this);
        b.setText(label);
        b.setAllCaps(false);
        b.setTextColor(textColor);
        b.setTextSize(14);
        b.setTypeface(Typeface.DEFAULT_BOLD);
        b.setBackground(roundRect(bgHex, 12, bgHex));
        b.setPadding(dp(14), dp(13), dp(14), dp(13));
        b.setMinHeight(0);
        b.setMinimumHeight(0);
        return b;
    }

    private Button smallBtn(String label, String bgHex, int textColor) {
        Button b = new Button(this);
        b.setText(label);
        b.setAllCaps(false);
        b.setTextColor(textColor);
        b.setTextSize(12);
        b.setBackground(roundRect(bgHex, 8, bgHex));
        b.setPadding(dp(10), dp(10), dp(10), dp(10));
        b.setMinHeight(0);
        b.setMinimumHeight(0);
        return b;
    }

    private GradientDrawable roundRect(String fillHex, int radiusDp, String strokeHex) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(Color.parseColor(fillHex));
        d.setCornerRadius(dp(radiusDp));
        d.setStroke(dp(1), Color.parseColor(strokeHex));
        return d;
    }

    private GradientDrawable circle(String fillHex) {
        GradientDrawable d = new GradientDrawable();
        d.setShape(GradientDrawable.OVAL);
        d.setColor(Color.parseColor(fillHex));
        return d;
    }

    private LinearLayout.LayoutParams marginBottom(int dpVal) {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.bottomMargin = dp(dpVal);
        return lp;
    }

    private LinearLayout.LayoutParams weightLp(float w, int rightMargin) {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, w);
        lp.rightMargin = rightMargin;
        return lp;
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }
}
