package com.turbodm.app

import android.annotation.SuppressLint
import android.content.Intent
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.webkit.WebChromeClient
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.OnBackPressedCallback
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder

class MainActivity : AppCompatActivity() {
    private lateinit var webView: WebView

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.statusBarColor = Color.parseColor("#0F131E")
        window.navigationBarColor = Color.parseColor("#0F131E")

        val svc = Intent(this, DownloadEngineService::class.java)
        ContextCompat.startForegroundService(this, svc)

        webView = WebView(this)
        webView.setBackgroundColor(Color.parseColor("#0F131E"))
        webView.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            mixedContentMode = WebSettings.MIXED_CONTENT_ALWAYS_ALLOW
        }
        webView.webViewClient = WebViewClient()
        webView.webChromeClient = WebChromeClient()
        setContentView(webView)

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                if (webView.canGoBack()) {
                    webView.goBack()
                } else {
                    moveTaskToBack(true)
                }
            }
        })

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            requestPermissions(arrayOf(android.Manifest.permission.POST_NOTIFICATIONS), 10)
        }

        val sharedUrl = extractSharedUrl(intent)
        Thread {
            waitForEngine(DownloadEngineService.activePort)
            runOnUiThread {
                loadDashboard(sharedUrl)
            }
        }.start()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        val sharedUrl = extractSharedUrl(intent)
        if (!sharedUrl.isNullOrBlank()) {
            loadDashboard(sharedUrl)
        }
    }

    private fun loadDashboard(addUrl: String?) {
        val port = DownloadEngineService.activePort
        val base = "http://127.0.0.1:$port/?mobile=1"
        val target = if (!addUrl.isNullOrBlank()) {
            "$base&addUrl=${URLEncoder.encode(addUrl, "UTF-8")}"
        } else {
            base
        }
        webView.loadUrl(target)
    }

    private fun extractSharedUrl(intent: Intent?): String? {
        if (intent?.action == Intent.ACTION_SEND && intent.type == "text/plain") {
            val txt = intent.getStringExtra(Intent.EXTRA_TEXT)?.trim() ?: return null
            val match = Regex("""https?://\S+""").find(txt)
            return match?.value
        }
        return null
    }

    private fun waitForEngine(port: Int) {
        repeat(40) {
            try {
                val conn = URL("http://127.0.0.1:$port/api/ping").openConnection() as HttpURLConnection
                conn.connectTimeout = 200
                conn.readTimeout = 200
                if (conn.responseCode == 200) {
                    conn.disconnect()
                    return
                }
                conn.disconnect()
            } catch (_: Exception) {
            }
            Thread.sleep(80)
        }
    }
}
