<?php
/**
 * Plugin Name: wpf VIP local tools
 * Description: WordPress VIP local-environment tweaks managed by wpf, adapted from VIP dev-env's dev-env-plugin.php: no forced two-factor, local integrations config, and `wp dev-env-add-admin`. wpf re-creates this file when the site starts.
 * Version: 1
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

if ( ! defined( 'DISABLE_JETPACK_WAF' ) ) {
	define( 'DISABLE_JETPACK_WAF', true );
}

// Two-factor: never forced locally, and no FIDO U2F (needs a real origin).
add_filter(
	'two_factor_providers',
	static function ( $providers ) {
		unset( $providers['Two_Factor_FIDO_U2F'] );
		return $providers;
	}
);
add_filter( 'wpcom_vip_is_two_factor_forced', '__return_false' );

// Integrations: read conf/vip/integrations-config/integrations.json in the site directory.
if ( defined( 'WPVIP_INTEGRATIONS_CONFIG_DIR' ) ) {
	add_filter(
		'vip_integrations_config_file_path',
		static function () {
			return constant( 'WPVIP_INTEGRATIONS_CONFIG_DIR' ) . '/integrations.json';
		}
	);
	add_filter(
		'vip_integrations_pre_load_config',
		static function ( $config, $path, $slug ) {
			if ( null === $config && is_readable( $path ) ) {
				$json = json_decode( (string) file_get_contents( $path ), true ); // phpcs:ignore WordPressVIPMinimum.Performance.FetchingRemoteData.FileGetContentsUnknown
				if ( is_array( $json ) ) {
					$config = $json[ $slug ] ?? array();
				}
			}
			return $config;
		},
		10,
		3
	);
}

if ( defined( 'WP_CLI' ) && WP_CLI && ! function_exists( 'dev_env_add_admin' ) ) {
	/**
	 * Creates an administrator (a super admin on every site of a multisite network).
	 *
	 * ## OPTIONS
	 *
	 * --username=<username>
	 * : New user's login.
	 *
	 * --password=<password>
	 * : New user's password.
	 *
	 * [--email=<email>]
	 * : New user's email (default <username>@go-vip.net).
	 *
	 * ## EXAMPLES
	 *
	 *     wp dev-env-add-admin --username=vipgo --password=password
	 *
	 * @param array $args       Positional arguments (unused).
	 * @param array $assoc_args Named arguments.
	 */
	function dev_env_add_admin( $args, $assoc_args ) {
		$username = $assoc_args['username'] ?? '';
		$password = $assoc_args['password'] ?? '';
		$email    = $assoc_args['email'] ?? $username . '@go-vip.net';
		if ( ! $username || ! $password ) {
			WP_CLI::error( 'Both username and password need to be provided!' );
		}
		if ( username_exists( $username ) ) {
			WP_CLI::line( sprintf( 'User "%s" already exists. Skipping creating it.', $username ) );
			return;
		}
		$user_id = wp_insert_user(
			array(
				'user_login' => $username,
				'user_pass'  => $password,
				'user_email' => $email,
				'role'       => 'administrator',
			)
		);
		if ( is_wp_error( $user_id ) ) {
			WP_CLI::error( sprintf( 'Failed to create user "%s": %s', $username, $user_id->get_error_message() ) );
		}
		WP_CLI::success( sprintf( 'User "%s" created.', $username ) );
		if ( is_multisite() ) {
			grant_super_admin( $user_id );
			foreach ( get_sites( array( 'number' => 0 ) ) as $site ) {
				$result = add_user_to_blog( $site->blog_id, $user_id, 'administrator' );
				if ( is_wp_error( $result ) ) {
					WP_CLI::warning( sprintf( 'Failed to add "%s" to site %d: %s', $username, $site->blog_id, $result->get_error_message() ) );
				}
			}
			WP_CLI::success( sprintf( 'User "%s" is a super admin on every site.', $username ) );
		}
	}
	WP_CLI::add_command( 'dev-env-add-admin', 'dev_env_add_admin' );
}
