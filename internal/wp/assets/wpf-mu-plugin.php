<?php
/**
 * Plugin Name: wpf local tools
 * Description: Local development helpers managed by wpf: per-site mail tagging, one-time login links, and trust for the local HTTPS certificate authority. wpf re-creates this file when the site starts.
 * Version: 1
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

// Tag captured mail with the site name so `wpf mail list` can filter by site.
add_action(
	'phpmailer_init',
	static function ( $mailer ) {
		$site = getenv( 'WPF_SITE' );
		if ( $site ) {
			$mailer->addCustomHeader( 'X-Tags', $site );
		}
	}
);

// Trust the local CA for requests the site makes to itself (Site Health, cron, REST loopbacks).
add_filter(
	'http_request_args',
	static function ( $args, $url ) {
		$ca = ini_get( 'openssl.cafile' );
		if ( ! $ca || ! is_readable( $ca ) ) {
			return $args;
		}
		$host = wp_parse_url( $url, PHP_URL_HOST );
		$home = wp_parse_url( home_url(), PHP_URL_HOST );
		if ( $host && $home && ( $host === $home || str_ends_with( $host, '.' . $home ) ) ) {
			$args['sslcertificates'] = $ca;
		}
		return $args;
	},
	10,
	2
);

// One-time login links created by `wpf login`.
add_action(
	'init',
	static function () {
		if ( empty( $_GET['wpf_login'] ) ) {
			return;
		}
		$dir   = getenv( 'WPF_RUN_DIR' );
		$token = (string) wp_unslash( $_GET['wpf_login'] );
		if ( ! $dir || ! preg_match( '/^[a-f0-9]{64}$/', $token ) ) {
			return;
		}
		$file    = $dir . '/login/' . hash( 'sha256', $token ) . '.json';
		$claimed = $file . '.claimed.' . bin2hex( random_bytes( 8 ) );
		// Atomically claim the token so concurrent requests cannot redeem it twice.
		if ( ! @rename( $file, $claimed ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors
			wp_die( 'This login link is invalid or has already been used. Run `wpf login` for a new one.', 'Login link invalid', array( 'response' => 403 ) );
		}
		$data = json_decode( (string) file_get_contents( $claimed ), true );
		@unlink( $claimed ); // phpcs:ignore WordPress.PHP.NoSilencedErrors
		if ( ! is_array( $data ) || (int) ( $data['expires'] ?? 0 ) < time() ) {
			wp_die( 'This login link has expired. Run `wpf login` for a new one.', 'Login link expired', array( 'response' => 403 ) );
		}
		$who  = (string) ( $data['user'] ?? '' );
		$user = false;
		if ( '' === $who ) {
			$admins = get_users(
				array(
					'role'    => 'administrator',
					'number'  => 1,
					'orderby' => 'ID',
				)
			);
			$user   = $admins ? $admins[0] : false;
		} else {
			$user = get_user_by( 'login', $who );
			if ( ! $user ) {
				$user = get_user_by( 'email', $who );
			}
			if ( ! $user && ctype_digit( $who ) ) {
				$user = get_user_by( 'id', (int) $who );
			}
		}
		if ( ! $user ) {
			wp_die( 'User not found.', 'Login failed', array( 'response' => 404 ) );
		}
		wp_set_current_user( $user->ID );
		wp_set_auth_cookie( $user->ID, true, is_ssl() );
		$redirect = (string) ( $data['redirect'] ?? '' );
		wp_safe_redirect( $redirect ? $redirect : admin_url() );
		exit;
	},
	1
);
