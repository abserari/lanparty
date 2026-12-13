package io.github.ljyloi.lanparty.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import androidx.core.app.NotificationCompat
import io.github.ljyloi.lanparty.R
import io.github.ljyloi.lanparty.core.mobile.Callback
import io.github.ljyloi.lanparty.core.mobile.Mobile
import io.github.ljyloi.lanparty.core.mobile.Session
import io.github.ljyloi.lanparty.model.ConnectionConfig
import io.github.ljyloi.lanparty.model.JsonParsers
import io.github.ljyloi.lanparty.model.LogLineUi
import io.github.ljyloi.lanparty.model.PingResultUi
import io.github.ljyloi.lanparty.model.VpnUiState
import io.github.ljyloi.lanparty.ui.MainActivity
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import org.json.JSONObject
import java.net.Inet4Address
import java.net.InetAddress
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

object VpnStateStore {
    private val _state = MutableStateFlow(VpnUiState())
    val state: StateFlow<VpnUiState> = _state.asStateFlow()

    @Volatile
    internal var activeSession: Session? = null

    private val timeFmt = SimpleDateFormat("HH:mm:ss", Locale.US)

    fun appendLog(tag: String, message: String) {
        val ts = synchronized(timeFmt) { timeFmt.format(Date()) }
        _state.update { cur ->
            val next = (cur.logs + LogLineUi(ts, tag, message)).takeLast(80)
            cur.copy(logs = next)
        }
    }

    fun updateState(transform: (VpnUiState) -> VpnUiState) {
        _state.update(transform)
    }

    fun pingVirtualIp(targetIp: String, count: Int = 4): PingResultUi {
        val sess = activeSession ?: throw IllegalStateException("隧道尚未就绪")
        val raw = sess.pingVirtualIP(targetIp, count)
        return JsonParsers.parsePingResult(raw)
    }
}

class LanPartyVpnService : VpnService(), Callback {

    private var session: Session? = null

    override fun onCreate() {
        super.onCreate()
        ensureNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopActiveSession()
                return START_NOT_STICKY
            }
            ACTION_START -> {
                val cfgJson = intent.getStringExtra(EXTRA_CONFIG_JSON).orEmpty()
                if (cfgJson.isBlank()) {
                    stopSelf()
                    return START_NOT_STICKY
                }
                startForegroundCompat(buildNotification("正在连接房间..."))
                startNewSession(cfgJson)
            }
        }
        return START_NOT_STICKY
    }

    override fun onRevoke() {
        VpnStateStore.appendLog("vpn", "系统收回了 VPN 权限，正在断开")
        stopActiveSession()
        super.onRevoke()
    }

    override fun onDestroy() {
        stopActiveSession()
        super.onDestroy()
    }

    private fun startNewSession(configJson: String) {
        session?.stop()
        session = null
        VpnStateStore.activeSession = null

        VpnStateStore.updateState { cur ->
            cur.copy(
                running = true,
                signalingState = "connecting",
                message = "正在探测网络并连接房间...",
                lastError = "",
            )
        }
        VpnStateStore.appendLog("vpn", "启动 LANParty 核心引擎")

        try {
            val newSession = Mobile.startSession(configJson, this)
            session = newSession
            VpnStateStore.activeSession = newSession
        } catch (e: Exception) {
            val errMsg = e.message ?: "启动失败"
            VpnStateStore.appendLog("error", errMsg)
            VpnStateStore.updateState { cur ->
                cur.copy(
                    running = false,
                    signalingState = "disconnected",
                    message = "启动失败",
                    lastError = errMsg,
                )
            }
            stopForegroundAndSelf()
        }
    }

    private fun stopActiveSession() {
        val current = session
        session = null
        VpnStateStore.activeSession = null
        if (current != null) {
            current.stop()
        } else {
            VpnStateStore.updateState { cur ->
                cur.copy(
                    running = false,
                    signalingState = "disconnected",
                    message = "已断开",
                )
            }
            stopForegroundAndSelf()
        }
    }

    override fun openTunnel(virtualIP: String, subnetCIDR: String, mtu: Int): Int {
        val (networkAddr, prefixLen) = parseIpv4Cidr(subnetCIDR)
        val safeMtu = mtu.coerceIn(1200, 1500)

        val builder = Builder()
            .setSession("LANParty")
            .setMtu(safeMtu)
            .addAddress(virtualIP, prefixLen)
            .addRoute(networkAddr, prefixLen)

        // Exclude LANParty itself from VPN routing so signaling WS, STUN, UDP hole punching,
        // and Relay packets always use the real physical Wi-Fi / 5G uplink without looping.
        try {
            builder.addDisallowedApplication(packageName)
        } catch (_: Exception) {
        }

        val pfd = builder.establish()
            ?: throw IllegalStateException("Android VpnService.establish() 返回空句柄，请重新授予 VPN 权限")

        VpnStateStore.appendLog("vpn", "虚拟网卡已就绪：$virtualIP/$prefixLen (MTU=$safeMtu)")
        // Detach FD ownership to Go's FDTUN (closed cleanly when WireGuard engine shuts down).
        return pfd.detachFd()
    }

    override fun closeTunnel() {
        VpnStateStore.appendLog("vpn", "虚拟网卡已关闭")
    }

    override fun onEvent(eventJSON: String) {
        try {
            val evt = JSONObject(eventJSON)
            val type = evt.optString("type")
            if (type == "log") {
                VpnStateStore.appendLog(
                    evt.optString("tag", "core"),
                    evt.optString("message"),
                )
                return
            }

            val snapObj = evt.optJSONObject("snapshot")
            if (snapObj != null) {
                VpnStateStore.updateState { cur ->
                    JsonParsers.parseSnapshot(snapObj, cur.logs)
                }
            }

            val latest = VpnStateStore.state.value
            when (type) {
                "ready", "path", "snapshot", "signaling" -> {
                    val subtitle = buildNotificationText(latest)
                    updateNotification(subtitle)
                }
                "stopped" -> {
                    val err = evt.optString("error")
                    if (err.isNotBlank()) {
                        VpnStateStore.appendLog("error", err)
                    }
                    session = null
                    VpnStateStore.activeSession = null
                    stopForegroundAndSelf()
                }
            }
        } catch (_: Exception) {
        }
    }

    private fun buildNotificationText(st: VpnUiState): String {
        if (st.virtualIp.isBlank()) {
            return st.message.ifBlank { "正在连接..." }
        }
        val pathPart = if (st.hostPathKind.isNotBlank()) {
            if (st.hostHasRtt) {
                "${st.hostPathKind} · ${st.hostRttMs.toInt()}ms"
            } else {
                st.hostPathKind
            }
        } else {
            "房间 ${st.roomCode}"
        }
        return "${st.virtualIp} · $pathPart"
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val mgr = getSystemService(NotificationManager::class.java)
            val channel = NotificationChannel(
                CHANNEL_ID,
                "LANParty 虚拟局域网连接",
                NotificationManager.IMPORTANCE_LOW,
            ).apply {
                description = "保持 LANParty P2P 虚拟局域网与游戏串流通道后台在线"
                setShowBadge(false)
            }
            mgr.createNotificationChannel(channel)
        }
    }

    private fun buildNotification(contentText: String): Notification {
        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, LanPartyVpnService::class.java).apply { action = ACTION_STOP },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_vpn_key)
            .setContentTitle("LANParty 虚拟局域网运行中")
            .setContentText(contentText)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(openIntent)
            .addAction(0, "断开连接", stopIntent)
            .build()
    }

    private fun startForegroundCompat(notification: Notification) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(
                NOTIFICATION_ID,
                notification,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE,
            )
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun updateNotification(text: String) {
        val mgr = getSystemService(NotificationManager::class.java)
        mgr.notify(NOTIFICATION_ID, buildNotification(text))
    }

    private fun stopForegroundAndSelf() {
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun parseIpv4Cidr(cidr: String): Pair<String, Int> {
        val parts = cidr.trim().split("/")
        val ipStr = parts.getOrNull(0).orEmpty().ifBlank { "10.10.0.0" }
        val prefix = parts.getOrNull(1)?.toIntOrNull()?.coerceIn(8, 30) ?: 24
        val addr = InetAddress.getByName(ipStr)
        if (addr !is Inet4Address) {
            return "10.10.0.0" to 24
        }
        val raw = addr.address
        val mask = if (prefix == 0) 0 else (-1 shl (32 - prefix))
        val ipInt = ((raw[0].toInt() and 0xFF) shl 24) or
            ((raw[1].toInt() and 0xFF) shl 16) or
            ((raw[2].toInt() and 0xFF) shl 8) or
            (raw[3].toInt() and 0xFF)
        val netInt = ipInt and mask
        val netStr = "${(netInt ushr 24) and 0xFF}.${(netInt ushr 16) and 0xFF}.${(netInt ushr 8) and 0xFF}.${netInt and 0xFF}"
        return netStr to prefix
    }

    companion object {
        private const val CHANNEL_ID = "lanparty_vpn_channel"
        private const val NOTIFICATION_ID = 1042
        const val ACTION_START = "io.github.ljyloi.lanparty.ACTION_START"
        const val ACTION_STOP = "io.github.ljyloi.lanparty.ACTION_STOP"
        const val EXTRA_CONFIG_JSON = "config_json"

        fun start(context: Context, config: ConnectionConfig) {
            val intent = Intent(context, LanPartyVpnService::class.java).apply {
                action = ACTION_START
                putExtra(EXTRA_CONFIG_JSON, config.toGoJson())
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        fun stop(context: Context) {
            val intent = Intent(context, LanPartyVpnService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }
    }
}
