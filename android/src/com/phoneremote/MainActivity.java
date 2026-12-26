package com.phoneremote;

import android.app.Activity;
import android.content.SharedPreferences;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Bundle;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup.LayoutParams;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.text.InputType;
import android.webkit.JavascriptInterface;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.InputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.SocketTimeoutException;
import java.net.URL;
import java.util.Collections;
import java.util.LinkedHashSet;
import java.util.Set;

/** Finds the PC on the local network, then shows its remote-control page. */
public class MainActivity extends Activity {
    private static final int PORT = 8765;

    private SharedPreferences prefs;
    private FrameLayout root;
    private LinearLayout searchView;
    private TextView message;
    private EditText address;
    private WebView web;
    private volatile int search; // number of the current search; older ones stop
    private boolean visible;
    private WifiManager.WifiLock fastWifi; // stops Wi-Fi power saving from adding lag

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        prefs = getSharedPreferences("app", MODE_PRIVATE);
        WifiManager wifi = (WifiManager) getApplicationContext().getSystemService(WIFI_SERVICE);
        if (wifi != null) {
            int mode = Build.VERSION.SDK_INT >= 29 ? WifiManager.WIFI_MODE_FULL_LOW_LATENCY : WifiManager.WIFI_MODE_FULL_HIGH_PERF;
            fastWifi = wifi.createWifiLock(mode, "PhoneRemote");
            fastWifi.setReferenceCounted(false);
        }
        root = new FrameLayout(this);
        setContentView(root);
        buildSearchView();
    }

    @Override
    protected void onStart() {
        super.onStart();
        visible = true;
        if (fastWifi != null) fastWifi.acquire();
        if (web == null) startSearch();
    }

    @Override
    protected void onStop() {
        super.onStop();
        visible = false;
        if (fastWifi != null) fastWifi.release();
        search++;
    }

    @Override
    protected void onDestroy() {
        search++;
        closeWeb();
        super.onDestroy();
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    private void buildSearchView() {
        searchView = new LinearLayout(this);
        searchView.setOrientation(LinearLayout.VERTICAL);
        searchView.setGravity(Gravity.CENTER);
        searchView.setPadding(dp(32), dp(24), dp(32), dp(24));

        message = new TextView(this);
        message.setTextSize(18);
        message.setGravity(Gravity.CENTER);
        searchView.addView(message, new LinearLayout.LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT));

        address = new EditText(this);
        address.setHint("PC address, like 192.168.1.20");
        address.setSingleLine(true);
        address.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        address.setImeOptions(EditorInfo.IME_ACTION_GO);
        address.setText(prefs.getString("host", ""));
        address.setOnEditorActionListener((v, id, e) -> { useTyped(); return true; });
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT);
        p.topMargin = dp(32);
        searchView.addView(address, p);

        Button connect = new Button(this);
        connect.setText("Connect");
        connect.setAllCaps(false);
        connect.setOnClickListener(v -> useTyped());
        searchView.addView(connect, new LinearLayout.LayoutParams(LayoutParams.MATCH_PARENT, dp(52)));
        root.addView(searchView);
    }

    private void useTyped() {
        String host = address.getText().toString().trim().replaceFirst("^https?://", "").replaceFirst("/.*$", "");
        if (host.isEmpty()) return;
        prefs.edit().putString("host", host).apply();
        startSearch();
    }

    private void startSearch() {
        final int me = ++search;
        message.setText("Looking for your PC…");
        new Thread(() -> {
            for (int round = 0; search == me; round++) {
                String found = findPc(prefs.getString("host", ""));
                if (found != null) {
                    runOnUiThread(() -> { if (search == me && visible) openPc(found); });
                    return;
                }
                if (round == 1) runOnUiThread(() -> {
                    if (search == me) message.setText("Still looking for your PC.\n\nCheck that Phone Remote is running there and that both are on the same network. You can also type the address shown on the PC.");
                });
                try { Thread.sleep(1000); } catch (InterruptedException e) { return; }
            }
        }).start();
    }

    /** Returns host:port, or null. Tries the last address first, then asks the whole network. */
    private String findPc(String last) {
        if (!last.isEmpty()) {
            String target = last.contains(":") ? last : last + ":" + PORT;
            if (isPc(target)) return target;
        }
        try (DatagramSocket s = new DatagramSocket()) {
            s.setBroadcast(true);
            byte[] ask = "phone-remote?".getBytes("US-ASCII");
            for (InetAddress a : broadcastAddresses()) {
                try { s.send(new DatagramPacket(ask, ask.length, a, PORT)); } catch (Exception ignored) { }
            }
            long end = System.currentTimeMillis() + 1500;
            byte[] buf = new byte[64];
            while (true) {
                int left = (int) (end - System.currentTimeMillis());
                if (left <= 0) return null;
                s.setSoTimeout(left);
                DatagramPacket r = new DatagramPacket(buf, buf.length);
                s.receive(r);
                String text = new String(buf, 0, r.getLength(), "US-ASCII");
                if (text.matches("phone-remote:\\d{1,5}")) {
                    String target = r.getAddress().getHostAddress() + ":" + text.substring(13);
                    if (isPc(target)) return target;
                }
            }
        } catch (SocketTimeoutException e) {
            return null;
        } catch (Exception e) {
            return null;
        }
    }

    private static Set<InetAddress> broadcastAddresses() throws Exception {
        Set<InetAddress> all = new LinkedHashSet<>();
        for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
            if (!n.isUp() || n.isLoopback()) continue;
            for (InterfaceAddress a : n.getInterfaceAddresses()) if (a.getBroadcast() != null) all.add(a.getBroadcast());
        }
        all.add(InetAddress.getByName("255.255.255.255"));
        return all;
    }

    private static boolean isPc(String target) {
        HttpURLConnection c = null;
        try {
            c = (HttpURLConnection) new URL("http://" + target + "/ping").openConnection();
            c.setConnectTimeout(1200);
            c.setReadTimeout(1200);
            byte[] b = new byte[32];
            try (InputStream in = c.getInputStream()) {
                int n = in.read(b);
                return n > 0 && new String(b, 0, n, "US-ASCII").equals("phone-remote");
            }
        } catch (Exception e) {
            return false;
        } finally {
            if (c != null) c.disconnect();
        }
    }

    private void openPc(String target) {
        prefs.edit().putString("host", target).apply();
        address.setText(target);
        closeWeb();
        keepScreenOn(true);
        web = new WebView(this);
        web.setBackgroundColor(0xFF101214);
        web.getSettings().setJavaScriptEnabled(true);
        web.getSettings().setDomStorageEnabled(true);
        web.getSettings().setTextZoom(100);
        web.setOverScrollMode(View.OVER_SCROLL_NEVER);
        web.addJavascriptInterface(new Object() {
            @JavascriptInterface
            public void lost() { runOnUiThread(MainActivity.this::searchAgain); }

            @JavascriptInterface
            public void keyboard() { runOnUiThread(MainActivity.this::openKeyboard); }

            @JavascriptInterface
            public void awake(boolean on) { runOnUiThread(() -> keepScreenOn(on)); }
        }, "PhoneApp");
        web.setWebViewClient(new WebViewClient() {
            @Override
            public void onReceivedError(WebView v, WebResourceRequest r, WebResourceError e) {
                if (r.isForMainFrame() && v == web) v.post(MainActivity.this::searchAgain);
            }

            @Override
            public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail d) {
                if (v == web) searchAgain();
                return true; // keep the app alive
            }
        });
        root.addView(web, new FrameLayout.LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT));
        searchView.setVisibility(View.GONE);
        web.loadUrl("http://" + target + "/");
    }

    private void keepScreenOn(boolean on) {
        if (on) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
    }

    /** Opens the keyboard for the page's text box, also when no finger asked for it just now. */
    private void openKeyboard() {
        if (web == null) return;
        web.requestFocus();
        InputMethodManager m = (InputMethodManager) getSystemService(INPUT_METHOD_SERVICE);
        if (m != null) m.showSoftInput(web, 0);
    }

    private void searchAgain() {
        closeWeb();
        searchView.setVisibility(View.VISIBLE);
        if (visible) startSearch();
    }

    private void closeWeb() {
        if (web == null) return;
        WebView old = web;
        web = null;
        root.removeView(old);
        old.destroy();
    }
}
