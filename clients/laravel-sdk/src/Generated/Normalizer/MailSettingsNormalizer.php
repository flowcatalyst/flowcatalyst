<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class MailSettingsNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\MailSettings::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\MailSettings::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\MailSettings();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('ingestPaused', $data) && \is_int($data['ingestPaused'])) {
            $data['ingestPaused'] = (bool) $data['ingestPaused'];
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
            unset($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
            unset($data['$schema']);
        }
        if (\array_key_exists('ingestBurst', $data) && $data['ingestBurst'] !== null) {
            $object->setIngestBurst($data['ingestBurst']);
            unset($data['ingestBurst']);
        }
        elseif (\array_key_exists('ingestBurst', $data) && $data['ingestBurst'] === null) {
            $object->setIngestBurst(null);
            unset($data['ingestBurst']);
        }
        if (\array_key_exists('ingestPaused', $data) && $data['ingestPaused'] !== null) {
            $object->setIngestPaused($data['ingestPaused']);
            unset($data['ingestPaused']);
        }
        elseif (\array_key_exists('ingestPaused', $data) && $data['ingestPaused'] === null) {
            $object->setIngestPaused(null);
            unset($data['ingestPaused']);
        }
        if (\array_key_exists('ingestRate', $data) && $data['ingestRate'] !== null) {
            $object->setIngestRate($data['ingestRate']);
            unset($data['ingestRate']);
        }
        elseif (\array_key_exists('ingestRate', $data) && $data['ingestRate'] === null) {
            $object->setIngestRate(null);
            unset($data['ingestRate']);
        }
        if (\array_key_exists('recipientPerDay', $data) && $data['recipientPerDay'] !== null) {
            $object->setRecipientPerDay($data['recipientPerDay']);
            unset($data['recipientPerDay']);
        }
        elseif (\array_key_exists('recipientPerDay', $data) && $data['recipientPerDay'] === null) {
            $object->setRecipientPerDay(null);
            unset($data['recipientPerDay']);
        }
        if (\array_key_exists('recipientPerHour', $data) && $data['recipientPerHour'] !== null) {
            $object->setRecipientPerHour($data['recipientPerHour']);
            unset($data['recipientPerHour']);
        }
        elseif (\array_key_exists('recipientPerHour', $data) && $data['recipientPerHour'] === null) {
            $object->setRecipientPerHour(null);
            unset($data['recipientPerHour']);
        }
        foreach ($data as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $object[$key] = $value;
            }
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $dataArray['ingestBurst'] = $data->getIngestBurst();
        $dataArray['ingestPaused'] = $data->getIngestPaused();
        $dataArray['ingestRate'] = $data->getIngestRate();
        $dataArray['recipientPerDay'] = $data->getRecipientPerDay();
        $dataArray['recipientPerHour'] = $data->getRecipientPerHour();
        foreach ($data->additionalPropertyEntries() as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $dataArray[$key] = $value;
            }
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\MailSettings::class => false];
    }
}