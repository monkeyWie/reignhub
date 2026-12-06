package dev.agenthub.ras;

import android.os.Bundle;
import android.os.Build;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.provider.Settings;
import android.provider.DocumentsContract;
import android.net.Uri;
import android.database.Cursor;
import android.provider.OpenableColumns;
import java.io.File;
import java.io.FileInputStream;
import java.io.OutputStream;
import java.util.Map;
import java.util.HashSet;
import java.util.Set;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.view.WindowManager;
import dev.oneo.nsgo.NsgoActivity;
import dev.oneo.nsgo.NsgoView;
import java.util.HashMap;

/** The official NSGo host API keeps native features outside app/protocol code. */
public final class RasActivity extends NsgoActivity {
    private static final int DOWNLOAD_DIRECTORY = 0x5248;
    private static final int DIRECTORY_ACCESS = Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_GRANT_WRITE_URI_PERMISSION;
    private static boolean downloadGrantsRestored;
    private NsgoView.HostReply directoryReply;
    boolean resumed;
    boolean screenAwake;
    NsgoView rasView;
    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        // Android also chooses an IME state when a newly opened window gains focus.
        getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_HIDDEN
                | WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        NsgoView view = (NsgoView)((ViewGroup)findViewById(android.R.id.content)).getChildAt(0);
        rasView = view;
        SharedPreferences folders = getSharedPreferences("download-directories", MODE_PRIVATE);
        if (!downloadGrantsRestored) {
            downloadGrantsRestored = true;
            // Only the last folder outlives the in-memory task list. Other apps
            // and other ReignHub features own their grants independently.
            String last = folders.getString("last", "");
            Set<String> retained = new HashSet<>(folders.getStringSet("grants", java.util.Collections.emptySet()));
            for (String uri : new HashSet<>(retained)) {
                if (uri.equals(last)) continue;
                try { getContentResolver().releasePersistableUriPermission(Uri.parse(uri), DIRECTORY_ACCESS); }
                catch (SecurityException ignored) { /* Already revoked. */ }
                retained.remove(uri);
            }
            folders.edit().putStringSet("grants", retained).apply();
        }
        view.handle("ras.focus-composer", (data, reply) -> {
            View entry = data instanceof String ? view.findViewWithTag(data) : null;
            View field = entry == null ? null : entry.findViewWithTag("chat-input");
            if (field instanceof EditText && field.isShown() && field.isEnabled() && !field.hasFocus()) {
                EditText editor = (EditText) field;
                boolean showOnFocus = editor.getShowSoftInputOnFocus();
                editor.setShowSoftInputOnFocus(false);
                try {
                    if (editor.requestFocus()) {
                        // A keyboard from the previous conversation may still be visible.
                        getSystemService(InputMethodManager.class).hideSoftInputFromWindow(editor.getWindowToken(), 0);
                    }
                } finally {
                    editor.setShowSoftInputOnFocus(showOnFocus);
                }
            }
            reply.resolve(null);
        });
        view.handle("ras.screen-awake", (data, reply) -> {
            screenAwake = data instanceof java.util.Map && Boolean.TRUE.equals(((java.util.Map<?,?>)data).get("enabled"));
            updateScreenAwake();
            reply.resolve(null);
        });
        ConnectionService.listener = running -> {
            HashMap<String,Object> stateInfo = new HashMap<>();
            stateInfo.put("running", running);
            view.send("ras.background-state", stateInfo);
        };
        ConnectionService.networkListener = () -> view.send("ras.network-change", new HashMap<String,Object>());
        view.handle("ras.background", (data, reply) -> ConnectionService.request(this, resumed, data, reply));
        view.handle("ras.background-settings", (data, reply) -> {
            // Open the system list; changing battery exemptions stays the user's choice.
            startActivity(new Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS));
            reply.resolve(null);
        });
        view.handle("ras.timezone", (data, reply) -> {
            java.util.TimeZone zone = java.util.TimeZone.getDefault();
            HashMap<String,Object> result = new HashMap<>();
            result.put("name", zone.getID());
            result.put("offsetSeconds", zone.getOffset(System.currentTimeMillis()) / 1000);
            reply.resolve(result);
        });
        view.handle("ras.device", (data, reply) -> {
            String name = null;
            try { name = Settings.Global.getString(getContentResolver(), "device_name"); }
            catch (SecurityException ignored) { /* Some OEMs protect this setting. */ }
            String model = Build.MODEL == null ? "" : Build.MODEL.trim();
            String brand = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.trim();
            // Keep a user/OEM friendly name. Add the brand only for a bare model code.
            if (name == null || name.trim().isEmpty()) name = model;
            name = name.trim();
            if (name.equalsIgnoreCase(model) && model.matches("(?i)(?=.*\\d)[a-z0-9_-]+") && !brand.isEmpty()
                    && !name.toLowerCase(java.util.Locale.ROOT).startsWith(brand.toLowerCase(java.util.Locale.ROOT)))
                name = brand + " " + name;
            if (name.isEmpty()) name = "Android";
            HashMap<String,Object> result = new HashMap<>();
            result.put("name", name);
            result.put("model", model);
            result.put("platform", "android");
            reply.resolve(result);
        });
        view.handle("ras.download-directory", (data, reply) -> {
            if (directoryReply != null) { reply.reject("已有目录选择窗口打开"); return; }
            directoryReply = reply;
            Intent pick = new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE)
                    .addFlags(DIRECTORY_ACCESS | Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION);
            String last = folders.getString("last", "");
            if (!last.isEmpty() && canWrite(Uri.parse(last))) {
                Uri tree = Uri.parse(last);
                pick.putExtra(DocumentsContract.EXTRA_INITIAL_URI,
                        DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree)));
            }
            try { startActivityForResult(pick, DOWNLOAD_DIRECTORY); }
            catch (RuntimeException e) { directoryReply = null; reply.reject(e.toString()); }
        });
        view.handle("ras.save-download", (data, reply) -> {
            Map<?,?> args = (Map<?,?>)data;
            new Thread(() -> writeDownload(args, reply), "attachment-save").start();
        });
        view.handle("ras.open-download", (data, reply) -> {
            Map<?,?> args = (Map<?,?>)data;
            try {
                Uri uri = Uri.parse((String)args.get("uri"));
                boolean folder = Boolean.TRUE.equals(args.get("folder"));
                if (folder) uri = DocumentsContract.buildDocumentUriUsingTree(uri, DocumentsContract.getTreeDocumentId(uri));
                String type = folder ? DocumentsContract.Document.MIME_TYPE_DIR : getContentResolver().getType(uri);
                Intent intent = new Intent(Intent.ACTION_VIEW).setDataAndType(uri, type)
                        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                startActivity(intent);
                reply.resolve(null);
            } catch (ActivityNotFoundException e) {
                reply.reject("设备上没有可打开此类型的应用");
            } catch (RuntimeException e) { reply.reject(e.toString()); }
        });
        openSession(getIntent());
    }
    @Override protected void onActivityResult(int request, int result, Intent data) {
        if (request != DOWNLOAD_DIRECTORY) { super.onActivityResult(request, result, data); return; }
        NsgoView.HostReply reply = directoryReply;
        directoryReply = null;
        if (reply == null) return;
        Uri tree = result == RESULT_OK && data != null ? data.getData() : null;
        if (tree == null) { reply.resolve(""); return; }
        if (!canWrite(tree)) { reply.reject("所选目录没有写入权限"); return; }
        if ((data.getFlags() & DIRECTORY_ACCESS) == DIRECTORY_ACCESS) {
            try {
                getContentResolver().takePersistableUriPermission(tree, DIRECTORY_ACCESS);
                SharedPreferences folders = getSharedPreferences("download-directories", MODE_PRIVATE);
                Set<String> grants = new HashSet<>(folders.getStringSet("grants", java.util.Collections.emptySet()));
                grants.add(tree.toString());
                folders.edit().putStringSet("grants", grants).putString("last", tree.toString()).apply();
            } catch (SecurityException ignored) { /* This provider granted access for this session only. */ }
        }
        reply.resolve(tree.toString());
    }

    private boolean canWrite(Uri tree) {
        return checkUriPermission(tree, android.os.Process.myPid(), android.os.Process.myUid(),
                Intent.FLAG_GRANT_WRITE_URI_PERMISSION) == PackageManager.PERMISSION_GRANTED;
    }

    private void writeDownload(Map<?,?> args, NsgoView.HostReply reply) {
        Uri created = null;
        try {
            File file = new File((String) args.get("source")).getCanonicalFile();
            if (!getCacheDir().getCanonicalFile().equals(file.getParentFile()) || !file.getName().startsWith("rh-download-"))
                throw new IllegalArgumentException("无效的下载文件");
            Uri tree = Uri.parse((String) args.get("directory"));
            if (!canWrite(tree)) {
                reply.resolve(java.util.Collections.singletonMap("directoryExpired", true));
                return;
            }
            Uri parent = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree));
            String name = (String) args.get("name");
            created = DocumentsContract.createDocument(getContentResolver(), parent, (String)args.get("mime"), name);
            if (created == null) throw new java.io.IOException("无法创建文件");
            try (FileInputStream in = new FileInputStream(file); OutputStream out = getContentResolver().openOutputStream(created)) {
                if (out == null) throw new java.io.IOException("无法打开文件");
                byte[] buf = new byte[65536];
                for (int count; (count = in.read(buf)) != -1;) out.write(buf, 0, count);
            }
            // Providers can rename duplicates. The returned document URI always identifies this copy.
            try (Cursor cursor = getContentResolver().query(created, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
                if (cursor != null && cursor.moveToFirst() && !cursor.isNull(0)) name = cursor.getString(0);
            } catch (RuntimeException ignored) { /* Display metadata is optional after a successful save. */ }
            HashMap<String,Object> result = new HashMap<>();
            result.put("name", name);
            result.put("uri", created.toString());
            reply.resolve(result);
        } catch (Exception e) {
            if (created != null) try { DocumentsContract.deleteDocument(getContentResolver(), created); } catch (Exception ignored) { }
            if (e instanceof SecurityException) {
                reply.resolve(java.util.Collections.singletonMap("directoryExpired", true));
                return;
            }
            reply.reject(e.toString());
        }
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        openSession(intent);
    }
    private void openSession(Intent intent) {
        String encoded = intent.getStringExtra(ConnectionService.SESSION);
        if (encoded == null || rasView == null) return;
        try {
            org.json.JSONObject task = new org.json.JSONObject(encoded);
            HashMap<String,Object> session = new HashMap<>();
            for (String key : new String[]{"target", "providerId", "id", "title"})
                session.put(key, task.optString(key));
            rasView.send("ras.open-session", session);
        } catch (org.json.JSONException ignored) { /* Ignore malformed external intents. */ }
        intent.removeExtra(ConnectionService.SESSION);
    }
    @Override protected void onResume() {
        super.onResume(); resumed = true;
        updateScreenAwake();
    }
    @Override protected void onPause() {
        resumed = false;
        updateScreenAwake();
        super.onPause();
    }
    @Override protected void onDestroy() {
        screenAwake = false;
        updateScreenAwake();
        ConnectionService.listener = null;
        ConnectionService.networkListener = null;
        stopService(new Intent(this, ConnectionService.class));
        super.onDestroy();
    }
    private void updateScreenAwake() {
        if (screenAwake && resumed) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
    }
}
