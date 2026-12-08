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
class FlagSummaryResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\FlagSummaryResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\FlagSummaryResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\FlagSummaryResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('exposeToClient', $data) && \is_int($data['exposeToClient'])) {
            $data['exposeToClient'] = (bool) $data['exposeToClient'];
        }
        if (\array_key_exists('inCode', $data) && \is_int($data['inCode'])) {
            $data['inCode'] = (bool) $data['inCode'];
        }
        if (\array_key_exists('killed', $data) && \is_int($data['killed'])) {
            $data['killed'] = (bool) $data['killed'];
        }
        if (\array_key_exists('pastReview', $data) && \is_int($data['pastReview'])) {
            $data['pastReview'] = (bool) $data['pastReview'];
        }
        if (\array_key_exists('allowedValues', $data) && $data['allowedValues'] !== null) {
            $values = [];
            foreach ($data['allowedValues'] as $value) {
                $values[] = $value;
            }
            $object->setAllowedValues($values);
        }
        elseif (\array_key_exists('allowedValues', $data) && $data['allowedValues'] === null) {
            $object->setAllowedValues(null);
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
        }
        if (\array_key_exists('applicationId', $data) && $data['applicationId'] !== null) {
            $object->setApplicationId($data['applicationId']);
        }
        elseif (\array_key_exists('applicationId', $data) && $data['applicationId'] === null) {
            $object->setApplicationId(null);
        }
        if (\array_key_exists('codeDefault', $data) && $data['codeDefault'] !== null) {
            $object->setCodeDefault($data['codeDefault']);
        }
        elseif (\array_key_exists('codeDefault', $data) && $data['codeDefault'] === null) {
            $object->setCodeDefault(null);
        }
        if (\array_key_exists('createdAt', $data) && $data['createdAt'] !== null) {
            $date = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['createdAt']);
            if (false === $date) {
                if (is_string($data['createdAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['createdAt'])) {
                    try {
                        $date = new \DateTime($data['createdAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['createdAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['createdAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setCreatedAt($date);
        }
        elseif (\array_key_exists('createdAt', $data) && $data['createdAt'] === null) {
            $object->setCreatedAt(null);
        }
        if (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] !== null) {
            $object->setDefaultOverride($data['defaultOverride']);
        }
        elseif (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] === null) {
            $object->setDefaultOverride(null);
        }
        if (\array_key_exists('description', $data) && $data['description'] !== null) {
            $object->setDescription($data['description']);
        }
        elseif (\array_key_exists('description', $data) && $data['description'] === null) {
            $object->setDescription(null);
        }
        if (\array_key_exists('exposeToClient', $data) && $data['exposeToClient'] !== null) {
            $object->setExposeToClient($data['exposeToClient']);
        }
        elseif (\array_key_exists('exposeToClient', $data) && $data['exposeToClient'] === null) {
            $object->setExposeToClient(null);
        }
        if (\array_key_exists('governance', $data) && $data['governance'] !== null) {
            $object->setGovernance($data['governance']);
        }
        elseif (\array_key_exists('governance', $data) && $data['governance'] === null) {
            $object->setGovernance(null);
        }
        if (\array_key_exists('id', $data) && $data['id'] !== null) {
            $object->setId($data['id']);
        }
        elseif (\array_key_exists('id', $data) && $data['id'] === null) {
            $object->setId(null);
        }
        if (\array_key_exists('inCode', $data) && $data['inCode'] !== null) {
            $object->setInCode($data['inCode']);
        }
        elseif (\array_key_exists('inCode', $data) && $data['inCode'] === null) {
            $object->setInCode(null);
        }
        if (\array_key_exists('key', $data) && $data['key'] !== null) {
            $object->setKey($data['key']);
        }
        elseif (\array_key_exists('key', $data) && $data['key'] === null) {
            $object->setKey(null);
        }
        if (\array_key_exists('killed', $data) && $data['killed'] !== null) {
            $object->setKilled($data['killed']);
        }
        elseif (\array_key_exists('killed', $data) && $data['killed'] === null) {
            $object->setKilled(null);
        }
        if (\array_key_exists('lifecycle', $data) && $data['lifecycle'] !== null) {
            $object->setLifecycle($data['lifecycle']);
        }
        elseif (\array_key_exists('lifecycle', $data) && $data['lifecycle'] === null) {
            $object->setLifecycle(null);
        }
        if (\array_key_exists('overrideCount', $data) && $data['overrideCount'] !== null) {
            $object->setOverrideCount($data['overrideCount']);
        }
        elseif (\array_key_exists('overrideCount', $data) && $data['overrideCount'] === null) {
            $object->setOverrideCount(null);
        }
        if (\array_key_exists('pastReview', $data) && $data['pastReview'] !== null) {
            $object->setPastReview($data['pastReview']);
        }
        elseif (\array_key_exists('pastReview', $data) && $data['pastReview'] === null) {
            $object->setPastReview(null);
        }
        if (\array_key_exists('reviewAfter', $data) && $data['reviewAfter'] !== null) {
            $object->setReviewAfter($data['reviewAfter']);
        }
        elseif (\array_key_exists('reviewAfter', $data) && $data['reviewAfter'] === null) {
            $object->setReviewAfter(null);
        }
        if (\array_key_exists('ruleCount', $data) && $data['ruleCount'] !== null) {
            $object->setRuleCount($data['ruleCount']);
        }
        elseif (\array_key_exists('ruleCount', $data) && $data['ruleCount'] === null) {
            $object->setRuleCount(null);
        }
        if (\array_key_exists('updatedAt', $data) && $data['updatedAt'] !== null) {
            $date_1 = \DateTime::createFromFormat('Y-m-d\TH:i:sP', $data['updatedAt']);
            if (false === $date_1) {
                if (is_string($data['updatedAt']) and 1 === preg_match('/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/', $data['updatedAt'])) {
                    try {
                        $date_1 = new \DateTime($data['updatedAt']);
                    } catch (\Exception) {
                        throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['updatedAt'], 'Y-m-d\TH:i:sP');
                    }
                } else {
                    throw new \FlowCatalyst\Generated\Runtime\Normalizer\InvalidDateException($data['updatedAt'], 'Y-m-d\TH:i:sP');
                }
            }
            $object->setUpdatedAt($date_1);
        }
        elseif (\array_key_exists('updatedAt', $data) && $data['updatedAt'] === null) {
            $object->setUpdatedAt(null);
        }
        if (\array_key_exists('valueType', $data) && $data['valueType'] !== null) {
            $object->setValueType($data['valueType']);
        }
        elseif (\array_key_exists('valueType', $data) && $data['valueType'] === null) {
            $object->setValueType(null);
        }
        if (\array_key_exists('version', $data) && $data['version'] !== null) {
            $object->setVersion($data['version']);
        }
        elseif (\array_key_exists('version', $data) && $data['version'] === null) {
            $object->setVersion(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $values = [];
        foreach ($data->getAllowedValues() as $value) {
            $values[] = $value;
        }
        $dataArray['allowedValues'] = $values;
        $dataArray['applicationCode'] = $data->getApplicationCode();
        $dataArray['applicationId'] = $data->getApplicationId();
        $dataArray['codeDefault'] = $data->getCodeDefault();
        $dataArray['createdAt'] = $data->getCreatedAt()->format('Y-m-d\TH:i:sP');
        $dataArray['defaultOverride'] = $data->getDefaultOverride();
        $dataArray['description'] = $data->getDescription();
        $dataArray['exposeToClient'] = $data->getExposeToClient();
        $dataArray['governance'] = $data->getGovernance();
        $dataArray['id'] = $data->getId();
        $dataArray['inCode'] = $data->getInCode();
        $dataArray['key'] = $data->getKey();
        $dataArray['killed'] = $data->getKilled();
        $dataArray['lifecycle'] = $data->getLifecycle();
        $dataArray['overrideCount'] = $data->getOverrideCount();
        $dataArray['pastReview'] = $data->getPastReview();
        if ($data->isInitialized('reviewAfter') && null !== $data->getReviewAfter()) {
            $dataArray['reviewAfter'] = $data->getReviewAfter();
        }
        $dataArray['ruleCount'] = $data->getRuleCount();
        $dataArray['updatedAt'] = $data->getUpdatedAt()->format('Y-m-d\TH:i:sP');
        $dataArray['valueType'] = $data->getValueType();
        $dataArray['version'] = $data->getVersion();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\FlagSummaryResponse::class => false];
    }
}